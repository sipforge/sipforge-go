package websocket_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/endpoint"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

const wait = 5 * time.Second

var loopback = netip.MustParseAddrPort("127.0.0.1:0")

func newEndpoint(t *testing.T, cfg sipforge.Config) *sipforge.Endpoint {
	t.Helper()
	ep, err := sipforge.NewEndpoint(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ep.Close(); err != nil {
			t.Errorf("close endpoint: %v", err)
		}
	})
	return ep
}

func register(t *testing.T, ep *sipforge.Endpoint, module sipforge.Module) {
	t.Helper()
	if _, err := ep.RegisterModule(module); err != nil {
		t.Fatal(err)
	}
}

func await[T any](t *testing.T, event <-chan T, what string) T {
	t.Helper()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case value := <-event:
		return value
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func publish[T any](t *testing.T, events chan<- T, value T) bool {
	t.Helper()
	select {
	case events <- value:
		return true
	default:
		t.Error("unexpected extra callback")
		return false
	}
}

func newRequest(t *testing.T, ep *sipforge.Endpoint, uri, method string) *sipforge.SendContext {
	t.Helper()
	token, err := sip.NewMethod([]byte(method))
	if err != nil {
		t.Fatal(err)
	}
	out, err := ep.NewRequest(sipforge.RequestSpec{
		Method:     token,
		TargetText: []byte(uri),
		FromText:   []byte("<sip:sender@example.test>"),
		ToText:     []byte("<sip:recipient@example.test>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sendRequest(t *testing.T, ep *sipforge.Endpoint, out *sipforge.SendContext, opts sipforge.StatelessOptions) sipforge.StatelessResult {
	t.Helper()
	results := make(chan sipforge.StatelessResult, 1)
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	if _, _, err := ep.SendRequest(ctx, out, opts, func(_ *sipforge.SendContext, result sipforge.StatelessResult) bool {
		publish(t, results, result)
		return false
	}); err != nil {
		out.Release()
		t.Fatalf("submit request: %v", err)
	}
	result := await(t, results, "local request completion")
	if result.Err != nil || result.Count == 0 {
		t.Fatalf("local request completion = %+v", result)
	}
	return result
}

type receivedRequest struct {
	context *sipforge.ReceiveContext
	frame   *sipforge.FrameRef
	err     error
}

func captureRequest(t *testing.T, events chan<- receivedRequest) func(*sipforge.ReceiveContext) bool {
	return func(in *sipforge.ReceiveContext) bool {
		frame, frameErr := in.HoldFrame()
		copied, copyErr := in.Clone()
		if !publish(t, events, receivedRequest{copied, frame, errors.Join(frameErr, copyErr)}) {
			if copied != nil {
				copied.Release()
			}
			if frame != nil {
				frame.Release()
			}
		}
		return true
	}
}

func requireRequest(t *testing.T, received receivedRequest, protocol, target string, direction transport.StreamDirection, size int) {
	t.Helper()
	if received.context != nil {
		t.Cleanup(received.context.Release)
	}
	if received.frame != nil {
		t.Cleanup(received.frame.Release)
	}
	if received.err != nil || received.context == nil || received.frame == nil {
		t.Fatalf("retain request: %v", received.err)
	}
	wire := received.frame.FrameBytes()
	if len(wire) != size || !bytes.Equal(wire, received.context.FrameBytes()) {
		t.Fatalf("wire extent = %d, want %d SIP bytes matching the clone", len(wire), size)
	}
	if !bytes.HasPrefix(wire, []byte("OPTIONS "+target+" SIP/2.0\r\n")) {
		t.Fatalf("request start line in %q, want target %q", wire, target)
	}
	if !bytes.Contains(wire, []byte("\r\nVia: SIP/2.0/"+protocol+" ")) {
		t.Fatalf("missing %s Via in %q", protocol, wire)
	}
	conn := received.context.Transport()
	stream, streamOK := conn.StreamInfo()
	peer, peerOK := received.context.Peer()
	if !streamOK || !peerOK || stream.Peer != peer || stream.Direction != direction || stream.State != transport.StreamConnected {
		t.Fatalf("stream = %+v, peer = %v, want connected direction %v", stream, peer, direction)
	}
	if info := conn.Info(); !info.Reliable || info.Datagram || info.Protocol != protocol || info.Secure != (protocol == "WSS") {
		t.Fatalf("transport properties = %+v", info)
	} else if (info.Family == transport.AddressFamilyIPv6) != peer.Addr().Unmap().Is6() {
		t.Fatalf("transport family %v does not match peer %s", info.Family, peer)
	}
}

func TestWebSocketAutomaticAndPinnedBidirectionalExchange(t *testing.T) {
	t.Run("IPv4", func(t *testing.T) { testBidirectionalExchange(t, loopback) })
	t.Run("IPv6", func(t *testing.T) { testBidirectionalExchange(t, netip.MustParseAddrPort("[::1]:0")) })
}

func testBidirectionalExchange(t *testing.T, bind netip.AddrPort) {
	t.Helper()
	const resource = "/sip/"
	server := newEndpoint(t, sipforge.Config{})
	client := newEndpoint(t, sipforge.Config{WebSocket: endpoint.WebSocketClientOptions{Path: resource}})
	listener, err := server.StartWS(bind, endpoint.WSListenerOptions{Path: resource})
	if bind.Addr().Is6() && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EPROTONOSUPPORT)) {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	serverRequests := make(chan receivedRequest, 2)
	clientRequests := make(chan receivedRequest, 2)
	serverResponses := make(chan int, 2)
	clientResponses := make(chan int, 2)

	register(t, server, sipforge.Module{
		Name:           "server-wire",
		ReceiveRequest: captureRequest(t, serverRequests),
		ReceiveResponse: func(in *sipforge.ReceiveContext) bool {
			return publish(t, serverResponses, in.Message().StatusCode())
		},
	})
	register(t, client, sipforge.Module{
		Name:           "client-wire",
		ReceiveRequest: captureRequest(t, clientRequests),
		ReceiveResponse: func(in *sipforge.ReceiveContext) bool {
			return publish(t, clientResponses, in.Message().StatusCode())
		},
	})

	address := listener.LocalAddr()
	target := "sip:recipient@" + address.String() + ";transport=ws"
	result := sendRequest(t, client, newRequest(t, client, target, "OPTIONS"), sipforge.StatelessOptions{})
	first := await(t, serverRequests, "automatically routed request")
	requireRequest(t, first, "WS", target, transport.StreamInbound, result.Count)
	if err := listener.Close(); err != nil {
		t.Fatalf("withdraw listener: %v", err)
	}
	if _, _, err := server.Respond(t.Context(), first.context, 200, "", nil, nil, sipforge.ResponseSendOptions{}, nil); err != nil {
		t.Fatalf("respond after listener withdrawal: %v", err)
	}
	if code := await(t, clientResponses, "response on surviving connection"); code != 200 {
		t.Fatalf("response status = %d", code)
	}

	unexpectedLookup := errors.New("pinned WebSocket request reached address lookup")
	if err := server.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
		t.Error(unexpectedLookup)
		done(nil, unexpectedLookup)
	}); err != nil {
		t.Fatal(err)
	}
	pinned := first.context.Transport().Retain()
	if pinned == nil {
		t.Fatal("could not retain inbound flow")
	}
	defer pinned.Release()
	const browserContact = "sip:browser@browser.invalid;transport=ws"
	result = sendRequest(t, server, newRequest(t, server, browserContact, "OPTIONS"), sipforge.StatelessOptions{Transport: pinned})
	second := await(t, clientRequests, "reverse request on held inbound connection")
	requireRequest(t, second, "WS", browserContact, transport.StreamOutbound, result.Count)
	if _, _, err := client.Respond(t.Context(), second.context, 200, "", nil, nil, sipforge.ResponseSendOptions{}, nil); err != nil {
		t.Fatalf("respond on outgoing connection: %v", err)
	}
	if code := await(t, serverResponses, "response to reverse request"); code != 200 {
		t.Fatalf("reverse response status = %d", code)
	}
}

func TestWebSocketReplyStaysOnReceivingConnection(t *testing.T) {
	server := newEndpoint(t, sipforge.Config{})
	client := newEndpoint(t, sipforge.Config{})
	listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	url := "ws://" + listener.LocalAddr().String() + "/"
	original, err := client.AcquireWebSocket(ctx, url, endpoint.WebSocketAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer original.Release()
	reused, err := client.AcquireWebSocket(ctx, url, endpoint.WebSocketAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reusedLocal := reused.LocalAddr()
	reused.Release()
	if reusedLocal != original.LocalAddr() {
		t.Fatalf("same URL used different local sockets: %s and %s", original.LocalAddr(), reusedLocal)
	}
	query, err := client.AcquireWebSocket(ctx, url+"?line=2", endpoint.WebSocketAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer query.Release()
	if query.LocalAddr() == original.LocalAddr() {
		t.Fatal("a different query reused the original connection")
	}
	substitute, err := client.AcquireWebSocket(ctx, url, endpoint.WebSocketAcquireOptions{DisableReuse: true})
	if err != nil {
		t.Fatal(err)
	}
	defer substitute.Release()
	if original.LocalAddr() == substitute.LocalAddr() {
		t.Fatalf("DisableReuse yielded the same connection at %s", original.LocalAddr())
	}

	serverRequests := make(chan receivedRequest, 2)
	clientRequests := make(chan receivedRequest, 2)
	responses := make(chan int, 2)
	register(t, server, sipforge.Module{
		Name:           "server-wire",
		ReceiveRequest: captureRequest(t, serverRequests),
		ReceiveResponse: func(in *sipforge.ReceiveContext) bool {
			return publish(t, responses, in.Message().StatusCode())
		},
	})
	register(t, client, sipforge.Module{Name: "client-wire", ReceiveRequest: captureRequest(t, clientRequests)})

	const firstURI = "sip:server@server.invalid;transport=ws"
	result := sendRequest(t, client, newRequest(t, client, firstURI, "OPTIONS"), sipforge.StatelessOptions{Transport: original})
	first := await(t, serverRequests, "request through original connection")
	requireRequest(t, first, "WS", firstURI, transport.StreamInbound, result.Count)
	pinned := first.context.Transport().Retain()
	if pinned == nil {
		t.Fatal("could not retain inbound flow")
	}
	defer pinned.Release()

	const secondURI = "sip:user@browser.invalid;transport=ws"
	result = sendRequest(t, server, newRequest(t, server, secondURI, "OPTIONS"), sipforge.StatelessOptions{Transport: pinned})
	second := await(t, clientRequests, "request for response affinity")
	requireRequest(t, second, "WS", secondURI, transport.StreamOutbound, result.Count)

	response, err := client.NewResponse(second.context, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if response.Message() != nil {
			response.Release()
		}
	}()
	snapshot, ok := substitute.StreamInfo()
	if !ok {
		t.Fatal("substitute lacks peer information")
	}
	if _, _, err := substitute.Send(ctx, response, snapshot.Peer, nil); err == nil || response.Message() == nil {
		t.Fatal("direct response on a different connection must fail before transfer")
	}
	if _, _, err := client.SendResponse(ctx, response, second.context, sipforge.ResponseSendOptions{
		StatelessOptions: sipforge.StatelessOptions{Transport: substitute},
	}, nil); err == nil || response.Message() == nil {
		t.Fatal("routed response on a different connection must fail before transfer")
	}
	if _, _, err := client.SendResponse(ctx, response, second.context, sipforge.ResponseSendOptions{}, nil); err != nil {
		t.Fatalf("respond on original flow: %v", err)
	}
	if code := await(t, responses, "reply on original connection"); code != 200 {
		t.Fatalf("reply status = %d", code)
	}

	if err := client.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
		t.Error("WebSocket response fell back to location")
		done(nil, errors.New("unexpected WebSocket fallback"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := original.ForceShutdown(); err != nil {
		t.Fatal(err)
	}
	late, err := client.NewResponse(second.context, 486, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if late.Message() != nil {
			late.Release()
		}
	}()
	if _, _, err := client.SendResponse(ctx, late, second.context, sipforge.ResponseSendOptions{}, nil); !errors.Is(err, sipforge.ErrTransportUnavailable) || late.Message() == nil {
		t.Fatalf("reply after loss = %v, want immediate transport-unavailable rejection", err)
	}
	if snapshot, ok := substitute.StreamInfo(); !ok || snapshot.State != transport.StreamConnected {
		t.Fatalf("independent connection changed state: %+v", snapshot)
	}
}

func TestWebSocketAutomaticContinuationRequiresCallbackApproval(t *testing.T) {
	for _, tt := range []struct {
		name    string
		approve bool
	}{{"decline", false}, {"approve", true}} {
		t.Run(tt.name, func(t *testing.T) {
			server := newEndpoint(t, sipforge.Config{})
			client := newEndpoint(t, sipforge.Config{})
			listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var attempts atomic.Int32
			rejecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempts.Add(1)
				http.Error(w, "no upgrade", http.StatusForbidden)
			}))
			defer rejecting.Close()
			deniedAddr := rejecting.Listener.Addr().(*net.TCPAddr).AddrPort()
			if err := client.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
				done([]sipforge.LocationCandidate{
					{Address: deniedAddr, Transport: transport.WS},
					{Address: listener.LocalAddr(), Transport: transport.WS},
				}, nil)
			}); err != nil {
				t.Fatal(err)
			}
			arrivals := make(chan receivedRequest, 2)
			register(t, server, sipforge.Module{Name: "fallback-wire", ReceiveRequest: captureRequest(t, arrivals)})
			results := make(chan sipforge.StatelessResult, 4)
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			const target = "sip:callee@edge.example.test;transport=ws"
			out := newRequest(t, client, target, "OPTIONS")
			if _, _, err := client.SendRequest(ctx, out, sipforge.StatelessOptions{}, func(_ *sipforge.SendContext, result sipforge.StatelessResult) bool {
				publish(t, results, result)
				return tt.approve && result.CanContinue
			}); err != nil {
				out.Release()
				t.Fatal(err)
			}
			first := await(t, results, "failed initial HTTP Upgrade")
			if failure, ok := errors.AsType[*transport.WebSocketUpgradeError](first.Err); !ok || failure.Status != http.StatusForbidden ||
				first.Count != 0 || !first.CanContinue || first.Candidate.Address != deniedAddr || attempts.Load() != 1 {
				t.Fatalf("first candidate failure = %+v, HTTP attempts = %d", first, attempts.Load())
			}
			if tt.approve {
				second := await(t, results, "authorized continuation")
				if second.Err != nil || second.Count <= 0 || second.CanContinue || second.Candidate.Address != listener.LocalAddr() {
					t.Fatalf("second candidate outcome = %+v", second)
				}
				requireRequest(t, await(t, arrivals, "request over alternate candidate"), "WS", target, transport.StreamInbound, second.Count)
				return
			}
			// Joining the endpoint rules out deferred delivery without a timed negative assertion.
			if err := client.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case result := <-results:
				t.Fatalf("unapproved continuation callback %+v", result)
			default:
			}
			select {
			case arrived := <-arrivals:
				if arrived.context != nil {
					arrived.context.Release()
				}
				if arrived.frame != nil {
					arrived.frame.Release()
				}
				t.Fatal("declined continuation transmitted a request")
			default:
			}
		})
	}
}

func TestWebSocketRawSubmissionPreservesExactOctets(t *testing.T) {
	server := newEndpoint(t, sipforge.Config{})
	client := newEndpoint(t, sipforge.Config{})
	listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	address := listener.LocalAddr()
	conn, err := client.AcquireWebSocket(ctx, "ws://"+address.String()+"/", endpoint.WebSocketAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	arrivals := make(chan []byte, 2)
	register(t, server, sipforge.Module{Name: "raw-wire", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		return publish(t, arrivals, bytes.Clone(in.FrameBytes()))
	}})
	register(t, client, sipforge.Module{Name: "raw-must-bypass-hooks", TransmitRequest: func(*sipforge.SendContext) error {
		t.Error("structured hook invoked by raw send")
		return errors.New("raw SIP must bypass structured hooks")
	}})

	completed := make(chan sipforge.TransportSendResult, 1)
	want := wireRequest("raw", "Content-Length: 3\r\n", []byte{0xc3, 0xff, 0x00})
	options := sipforge.RawSendOptions{Transport: conn}
	result, pending, err := client.SendRaw(ctx, want, address, options, func(result sipforge.TransportSendResult) {
		publish(t, completed, result)
	})
	if err != nil {
		t.Fatal(err)
	}
	if pending {
		result = await(t, completed, "pending raw message result")
	}
	if result.Err != nil || result.Count != len(want) {
		t.Fatalf("raw send result = %+v, want %d SIP bytes", result, len(want))
	}
	if got := await(t, arrivals, "raw SIP bytes"); !bytes.Equal(got, want) {
		t.Fatalf("raw SIP payload = %q, want %q", got, want)
	}

	bad := wireRequest("bad-length", "Content-Length: 0\r\n", []byte{0})
	if _, _, err := client.SendRaw(ctx, bad, address, options, nil); err == nil {
		t.Fatal("accepted raw SIP message with surplus data")
	}
	uri, err := sip.ParseURI([]byte("sip:"+address.String()+";transport=ws"), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, tail, _ := bytes.Cut(wireRequest("response-routing", "Content-Length: 0\r\n", nil), []byte("\r\n"))
	response := append([]byte("SIP/2.0 200 OK\r\n"), tail...)
	if err := client.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
		t.Error("raw WebSocket response without original transport reached location")
		done(nil, errors.New("unexpected WebSocket fallback"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.SendRawURI(ctx, response, uri, sipforge.RawSendOptions{}, nil); !errors.Is(err, sipforge.ErrUnsuitableTransport) {
		t.Fatalf("unbound raw response = %v, want unsuitable transport", err)
	}
}
