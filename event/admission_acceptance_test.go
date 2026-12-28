package event_test

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

const eventPeerWait = 2 * time.Second

func eventValue(t *testing.T, message *sip.Message, field sip.HeaderType) string {
	t.Helper()
	_, row, found := message.FindHeaderByType(field, 0)
	if !found {
		t.Fatalf("missing header of type %v", field)
	}
	return string(row.Value())
}

func newSubscribePeer(t *testing.T, endpoint *sipforge.Endpoint) (*net.UDPConn, *sipforge.Transport) {
	t.Helper()
	transport, err := endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer, transport
}

func subscribePeerWrite(t *testing.T, peer *net.UDPConn, remote netip.AddrPort, wire []byte) {
	t.Helper()
	n, err := peer.WriteToUDPAddrPort(wire, remote)
	if err != nil || n != len(wire) {
		t.Fatalf("write %d of %d SIP bytes: %v", n, len(wire), err)
	}
}

func subscribePeerRead(t *testing.T, peer *net.UDPConn, remote netip.AddrPort) ([]byte, *sip.Message) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(eventPeerWait)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4096)
	n, source, err := peer.ReadFromUDPAddrPort(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if source != remote {
		t.Fatalf("SIP packet source = %v, want %v", source, remote)
	}
	wire := buffer[:n:n]
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatalf("parse SIP response %q: %v", wire, err)
	}
	return wire, message
}

func subscribeWire(peer *net.UDPConn, target netip.AddrPort, eventRows string) []byte {
	return fmt.Appendf(nil, "SUBSCRIBE sip:notifier@%s SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP %s;branch=z9hG4bK-acceptance;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: <sip:subscriber@example.test>;tag=initial\r\n"+
		"To: <sip:notifier@example.test>\r\nCall-ID: subscribe-admission@example.test\r\n"+
		"CSeq: 33 SUBSCRIBE\r\nContact: <sip:subscriber@%s>\r\n"+
		"%sExpires: 60\r\nContent-Length: 0\r\n\r\n",
		target, peer.LocalAddr(), peer.LocalAddr(), eventRows)
}

func requireSubscribeRefusal(t *testing.T, message *sip.Message, code int) {
	t.Helper()
	if message.IsRequest() || message.StatusCode() != code || eventValue(t, message, sip.HeaderCSeq) != "33 SUBSCRIBE" ||
		eventValue(t, message, sip.HeaderCallID) != "subscribe-admission@example.test" {
		t.Fatalf("response does not match the SUBSCRIBE refusal: status %d, method %q", message.StatusCode(), message.Method().Token())
	}
}

func requireQuietSubscribePeer(t *testing.T, peer *net.UDPConn) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(35 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4096)
	n, _, err := peer.ReadFromUDPAddrPort(buffer)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("received unexpected traffic after refusal: %q, %v", buffer[:n], err)
	}
}

func waitEventValue[T any](t *testing.T, channel <-chan T) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(eventPeerWait):
		t.Fatal("timed out waiting for event test observation")
		var zero T
		return zero
	}
}

func TestEventInitialSubscribeDefaultsToNativeRefusalAndReplays(t *testing.T) {
	for _, tc := range []struct {
		name      string
		eventRows string
		status    int
		cause     error
	}{
		{name: "unknown event", eventRows: "Event: unavailable;id=initial\r\n", status: 489, cause: event.ErrUnsupportedPackage},
		{name: "missing event", status: 489, cause: event.ErrMissingEvent},
		{name: "subscriber-only registration", eventRows: "o: subscriber-only\r\n", status: 489, cause: event.ErrUnsupportedPackage},
		{name: "invalid ID in single Event", eventRows: "Event: unavailable;id=\r\n", status: 400, cause: event.ErrInvalidSubscribe},
		{name: "malformed compact duplicate", eventRows: "Event: available;id=initial\r\no: available;id=\r\n", status: 400, cause: event.ErrInvalidSubscribe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
			type observation struct {
				key         sipforge.TransactionKey
				err         error
				verifyErr   error
				draftExists bool
			}
			seen := make(chan observation, 3)
			service := newEventService(t, endpoint, event.ServiceOptions{
				OnSubscribe: func(service *event.Service, in *sipforge.ReceiveContext) bool {
					key, err := in.TransactionKey(sipforge.TransactionServer, in.Message().Method())
					verified, verifyErr := service.VerifySubscribe(in, false)
					hasDraft := verified.Response != nil
					verified.Response.Release()
					seen <- observation{key: key, err: err, verifyErr: verifyErr, draftExists: hasDraft}
					return false
				},
			})
			registerEventPackage(t, service, event.Package{Name: "subscriber-only", DefaultExpires: 60})
			registerEventPackage(t, service, event.Package{Name: "available", DefaultExpires: 90, Notifier: true})
			peer, transport := newSubscribePeer(t, endpoint)
			wire := subscribeWire(peer, transport.LocalAddr(), tc.eventRows)
			subscribePeerWrite(t, peer, transport.LocalAddr(), wire)
			observed := waitEventValue(t, seen)
			if observed.err != nil {
				t.Fatal(observed.err)
			}
			if !errors.Is(observed.verifyErr, tc.cause) || observed.draftExists {
				t.Fatalf("verification without draft = %v, draft=%t, want %v", observed.verifyErr, observed.draftExists, tc.cause)
			}
			firstWire, response := subscribePeerRead(t, peer, transport.LocalAddr())
			requireSubscribeRefusal(t, response, tc.status)
			subscribePeerWrite(t, peer, transport.LocalAddr(), wire)
			replayWire, replay := subscribePeerRead(t, peer, transport.LocalAddr())
			requireSubscribeRefusal(t, replay, tc.status)
			if !bytes.Equal(firstWire, replayWire) {
				t.Fatalf("refusal replay changed wire bytes: first %q, replay %q", firstWire, replayWire)
			}

			transaction := endpoint.FindTransaction(observed.key)
			if transaction == nil {
				t.Fatal("default rejection did not retain an ordinary server transaction")
			}
			defer transaction.Release()
			info := transaction.Info()
			if info.Role != sipforge.TransactionServer || info.StatusCode != tc.status || info.State != sipforge.TransactionCompleted {
				t.Fatalf("default refusal transaction = %+v", info)
			}
			if dialog := transaction.Dialog(); dialog != nil {
				defer dialog.Release()
				t.Fatal("default refusal created a dialog")
			}
			requireQuietSubscribePeer(t, peer)
			select {
			case <-seen:
				t.Fatal("the application received the retransmitted SUBSCRIBE")
			default:
			}
		})
	}
}

func TestEventApplicationCanVerifyAndRefuseInitialSubscribe(t *testing.T) {
	for _, tc := range []struct {
		name, token string
		known       bool
		code        int
	}{
		{name: "known package decided by application", token: "Example", known: true, code: 403},
		{name: "unknown package decided by application", token: "unknown", code: 489},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
			type verification struct {
				known           bool
				event, pkg      string
				rejectionStatus int
				err             error
			}
			outcomes := make(chan verification, 2)
			service := newEventService(t, endpoint, event.ServiceOptions{
				OnSubscribe: func(service *event.Service, in *sipforge.ReceiveContext) bool {
					verified, verifyErr := service.VerifySubscribe(in, true)
					local := verification{
						known: verifyErr == nil, event: string(verified.Event.Name), pkg: verified.Package.Name,
					}
					if verified.Response != nil {
						local.rejectionStatus = verified.Response.Message().StatusCode()
						verified.Response.Release()
					}
					result, pending, err := endpoint.RespondStateful(t.Context(), in, tc.code, "Application refusal", nil, nil, sipforge.StatefulResponseOptions{})
					if err == nil && !pending {
						err = result.Err
					}
					local.err = err
					outcomes <- local
					return true
				},
			})
			registerEventPackage(t, service, event.Package{
				Name: "example", DefaultExpires: 90, MediaTypes: []string{"application/example+xml"}, Notifier: true,
			})
			peer, transport := newSubscribePeer(t, endpoint)
			wire := subscribeWire(peer, transport.LocalAddr(), "o: "+tc.token+";id=initial\r\n")
			subscribePeerWrite(t, peer, transport.LocalAddr(), wire)
			observation := waitEventValue(t, outcomes)
			if observation.err != nil {
				t.Fatal(observation.err)
			}
			if observation.known != tc.known {
				t.Fatalf("verification = %+v, want known=%t", observation, tc.known)
			}
			if tc.known && (observation.pkg != "example" || observation.event != tc.token || observation.rejectionStatus != 0) {
				t.Fatalf("supported package verification = %+v", observation)
			}
			if !tc.known && observation.rejectionStatus != 489 {
				t.Fatalf("unsupported package verification did not prepare unsent 489: %+v", observation)
			}
			replyWire, reply := subscribePeerRead(t, peer, transport.LocalAddr())
			requireSubscribeRefusal(t, reply, tc.code)
			if !bytes.Contains(replyWire, []byte(" Application refusal\r\n")) {
				t.Fatalf("response came from the verifier or fallback rather than the application: %q", replyWire)
			}
			requireQuietSubscribePeer(t, peer)
		})
	}
}
