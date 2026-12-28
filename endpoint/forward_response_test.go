package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestForwardResponseCopyRemovesOneLogicalVia(t *testing.T) {
	e, tr, received := newForwardCopyReceiver(t)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const ownVia = "SIP/2.0/UDP proxy.example.test:5081;branch=z9hG4bK-own"
	const nextVia = "SIP/2.0/TCP upstream.example.test:5082;branch=z9hG4bK-next;received=192.0.2.9;rport=5083;ext=carry"
	const lastVia = "SIP/2.0/UDP last.example.test;branch=z9hG4bK-last;received=198.51.100.10"
	const reason = "Custom Reason"
	const fields = "From: Caller <sip:caller@example.test>;tag=forward-request\r\n" +
		"To: Service <sip:service@example.test>;tag=downstream-answer\r\n" +
		"Call-ID: response-copy@example.test\r\nCSeq: 37 OPTIONS\r\n" +
		"Record-Route: <sip:proxy1.example.test;lr>, <sip:proxy2.example.test;lr>\r\n" +
		"X-Forward-Trace: carry this response\r\n" +
		"Content-Type: text/plain\r\nContent-Length: 3\r\n\r\na\x00b"
	for _, tc := range []struct {
		name, rows string
		want       []string
	}{
		{"grouped", "v: " + ownVia + ", " + nextVia + "\r\nVia: " + lastVia + "\r\n", []string{nextVia, lastVia}},
		{"local only", "Via: " + ownVia + "\r\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := []byte("SIP/2.0 202 " + reason + "\r\n" + tc.rows + fields)
			in := forwardReceiveFixture(t, peer, tr, received, wire)
			out, next, err := e.PrepareForwardResponse(in)
			if err != nil {
				t.Fatal(err)
			}
			releaseForwardDraft(t, out)
			requireForwardValues(t, in.Message(), "Via", append([]string{ownVia}, tc.want...)...)
			if len(tc.want) != 0 {
				result, pending, err := e.SendForwardResponse(t.Context(), in, nil)
				if !errors.Is(err, ErrInvalidTransaction) || pending || result != (TransportSendResult{}) {
					t.Fatalf("sending outside a transaction callback = %+v, pending %t, %v", result, pending, err)
				}
			}
			in.Release()

			message := out.Message()
			requireForwardValues(t, message, "Via", tc.want...)
			requireForwardValues(t, message, "From", "Caller <sip:caller@example.test>;tag=forward-request")
			requireForwardValues(t, message, "To", "Service <sip:service@example.test>;tag=downstream-answer")
			requireForwardValues(t, message, "Call-ID", "response-copy@example.test")
			requireForwardValues(t, message, "CSeq", "37 OPTIONS")
			requireForwardValues(t, message, "Record-Route", "<sip:proxy1.example.test;lr>", "<sip:proxy2.example.test;lr>")
			requireForwardValues(t, message, "X-Forward-Trace", "carry this response")
			if message.StatusCode() != 202 || string(message.ReasonPhrase()) != reason || !bytes.Equal(message.Body().Bytes(), []byte{'a', 0, 'b'}) {
				t.Fatalf("copied response = %d %q %q", message.StatusCode(), message.ReasonPhrase(), message.Body().Bytes())
			}
			if len(tc.want) == 0 {
				if next != nil {
					t.Fatalf("local result produced upstream hop %+v", next)
				}
			} else {
				if next == nil {
					t.Fatal("grouped response lost its next hop")
				}
				index, _, found := message.FindHeaderByType(sip.HeaderVia, 0)
				if !found {
					t.Fatal("grouped response has no surviving Via")
				}
				replacement := preparationHeader(t, "Via", []byte(lastVia))
				if err := message.ReplaceHeader(index, replacement); err != nil {
					t.Fatal(err)
				}
				addr, hasPort := next.SentByPort()
				state, rport := next.RPort()
				branch, _ := next.Branch()
				if string(next.Transport()) != "TCP" || string(next.SentByHost()) != "upstream.example.test" ||
					!hasPort || addr != 5082 || string(next.Received()) != "192.0.2.9" ||
					state != sip.ViaRPortNumbered || rport != 5083 || string(branch) != "z9hG4bK-next" {
					t.Fatalf("independent next Via changed after editing the prepared message: %+v", next)
				}
			}
		})
	}
	requireEndpointUDPQuiet(t, peer)
}

type forwardReplyFixture struct {
	status                     int
	proxyVia, callID, sequence string
	upstreamVia                string
	localOnly                  bool
}

func (reply forwardReplyFixture) encode(t *testing.T, sent *sip.Message) []byte {
	t.Helper()
	vias := inviteACKValues(sent, "Via")
	if len(vias) < 2 {
		t.Fatalf("forwarded wire missing proxy and upstream Via: %q", vias)
	}
	if reply.proxyVia != "" {
		vias[0] = reply.proxyVia
	}
	if reply.upstreamVia != "" {
		vias[1] = reply.upstreamVia
	}
	if reply.localOnly {
		vias = vias[:1]
	}
	from := preparedHeader(t, sent, sip.HeaderFrom).Value()
	to := preparedHeader(t, sent, sip.HeaderTo).Value()
	callID := reply.callID
	if callID == "" {
		callID = string(preparedHeader(t, sent, sip.HeaderCallID).Value())
	}
	sequence := reply.sequence
	if sequence == "" {
		sequence = string(preparedHeader(t, sent, sip.HeaderCSeq).Value())
	}
	tag := ";tag=downstream-answer"
	if reply.status == 100 {
		tag = ""
	}
	return fmt.Appendf(nil, "SIP/2.0 %d %s\r\nv: %s\r\nFrom: %s\r\nTo: %s%s\r\nCall-ID: %s\r\nCSeq: %s\r\n"+
		"Record-Route: <sip:proxy-one.example.test;lr>\r\nX-Forward-Trace: downstream\r\n"+
		"Content-Type: text/plain\r\nContent-Length: 3\r\n\r\nr\x00x",
		reply.status, sip.DefaultReasonPhrase(reply.status), strings.Join(vias, ", "), from, to, tag, callID, sequence)
}

func TestForwardStatefulResponseUsesPairedLiveUpstream(t *testing.T) {
	for _, tc := range []struct {
		name                                                              string
		wrong, retire, recreate, local, composite, wrongVia, editResponse bool
	}{
		{name: "matched"},
		{name: "matched composite", composite: true},
		{name: "unrelated upstream", wrong: true},
		{name: "retired upstream", retire: true},
		{name: "replacement has same wire identity", retire: true, recreate: true},
		{name: "wrong remaining Via", wrongVia: true},
		{name: "local only", local: true},
		{name: "response hook changes Via transport", editResponse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, received := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
			ingress := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			egress := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			source := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			destination := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			destinationAddr := udpEndpointTestAddr(destination)
			const ownBranch = "z9hG4bK-forward-exact"
			const wirePublication = "actual-proxy.example.test:6081"
			rewrite := preparationHeader(t, "Via", []byte("SIP/2.0/UDP "+wirePublication+";branch="+ownBranch+";rport"))
			var changeResponseVia atomic.Bool
			changeResponseVia.Store(tc.editResponse)
			registerEndpointDispatchTest(t, e, Module{
				Name: "forward-transport-via", TransmitRequest: func(out *SendContext) error {
					return out.Message().ReplaceTopVia(rewrite)
				},
				TransmitResponse: func(out *SendContext) error {
					message := out.Message()
					if message.StatusCode() != 200 || !changeResponseVia.Swap(false) {
						return nil
					}
					index, via, present := message.FindHeaderByType(sip.HeaderVia, 0)
					if !present {
						return errors.New("test hook found no Via to edit")
					}
					value, matched := bytes.CutPrefix(via.Value(), []byte("SIP/2.0/UDP"))
					if !matched {
						return errors.New("test hook expected an upstream UDP Via")
					}
					changed, _, err := sip.ParseHeaderValue([]byte("Via"), append([]byte("SIP/2.0/TCP"), value...))
					if err != nil {
						return err
					}
					return message.ReplaceHeader(index, changed)
				},
			})

			target := "sip:" + destinationAddr.String()
			upstreamVia := fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=z9hG4bK-upstream;rport\r\n", udpEndpointTestAddr(source))
			const lower = "SIP/2.0/TCP prior.example.test:5091;branch=z9hG4bK-prior;received=192.0.2.9"
			wire := forwardRequestFixture(target, upstreamVia+"Via: "+lower+"\r\n", "5", false)
			writeEndpointUDPTest(t, source, ingress.LocalAddr(), wire)
			upstream, in, _ := nonInviteServerTestRegister(t, e, received)
			originalVias := inviteACKValues(in.Message(), "Via")
			if len(originalVias) != 2 || originalVias[1] != lower {
				t.Fatalf("original upstream Via list = %q", originalVias)
			}
			out, err := e.PrepareForwardRequest(in, ForwardRequestOptions{Branch: []byte(ownBranch), Upstream: upstream})
			if err != nil {
				t.Fatal(err)
			}
			releaseForwardDraft(t, out)

			var returnTo atomic.Pointer[Transaction]
			returnTo.Store(upstream)
			type observation struct {
				status  int
				result  TransportSendResult
				pending bool
				err     error
			}
			callbacks := make(chan observation, 8)
			forward := func(tx *Transaction, in *ReceiveContext) {
				if in == nil || in.Transaction() != tx {
					callbacks <- observation{err: errors.New("missing response callback transaction")}
					return
				}
				result, pending, err := e.SendForwardResponse(t.Context(), in, returnTo.Load())
				callbacks <- observation{in.Message().StatusCode(), result, pending, err}
				if tc.editResponse {
					result, pending, err := e.SendForwardResponse(t.Context(), in, returnTo.Load())
					callbacks <- observation{in.Message().StatusCode(), result, pending, err}
				}
			}
			var client *Transaction
			if tc.composite {
				options := StatefulRequestOptions{StatelessOptions: StatelessOptions{Transport: egress}, ReturnTransaction: true}
				client, err = e.SendStatefulRequest(t.Context(), out, options, func(tx *Transaction, event TransactionEvent) {
					if event.Receive != nil {
						forward(tx, event.Receive)
					}
				})
			} else {
				client, err = e.NewClientTransaction(out, nil)
				if err == nil {
					_, _, err = client.SendRequest(t.Context(), out, egress, destinationAddr, TransactionClientOptions{OnResponse: forward})
				}
			}
			if client != nil {
				t.Cleanup(client.Release)
			}
			if err != nil || client == nil || out.Message() != nil {
				t.Fatalf("admit forwarding client = %v, %v, owned %t", client, err, out.Message() != nil)
			}
			sent, from := readEndpointUDPTest(t, destination)
			if from != egress.LocalAddr() {
				t.Fatalf("downstream request came from %v; want %v", from, egress.LocalAddr())
			}
			sentMessage := parseInviteACKFixture(t, sent)
			vias := inviteACKValues(sentMessage, "Via")
			wantTop := "SIP/2.0/UDP " + wirePublication + ";branch=" + ownBranch + ";rport"
			if len(vias) != 3 || vias[0] != wantTop {
				t.Fatalf("outgoing Via list = %q; want actual transport-hook top %q", vias, wantTop)
			}
			if tc.retire {
				if err := upstream.Terminate(0); err != nil {
					t.Fatal(err)
				}
			}
			if tc.wrong || tc.recreate {
				other := wire
				if tc.wrong {
					other = bytes.Replace(wire, []byte("z9hG4bK-upstream"), []byte("z9hG4bK-unrelated"), 1)
				}
				writeEndpointUDPTest(t, source, ingress.LocalAddr(), other)
				newUpstream, _, _ := nonInviteServerTestRegister(t, e, received)
				returnTo.Store(newUpstream)
				if tc.recreate && newUpstream.Info().Key != upstream.Info().Key {
					t.Fatal("replacement transaction did not reproduce the original wire identity")
				}
			}
			reply := func(fixture forwardReplyFixture) {
				t.Helper()
				writeEndpointUDPTest(t, destination, egress.LocalAddr(), fixture.encode(t, sentMessage))
			}
			if tc.name == "matched" {
				reply(forwardReplyFixture{status: 486, proxyVia: strings.Replace(vias[0], ownBranch, "z9hG4bK-unmatched", 1)})
				reply(forwardReplyFixture{status: 486, proxyVia: strings.Replace(vias[0], wirePublication, "wrong-proxy.example.test:6081", 1)})
				reply(forwardReplyFixture{status: 486, callID: "different@example.test"})
				reply(forwardReplyFixture{status: 486, sequence: "38 OPTIONS"})
				reply(forwardReplyFixture{status: 100})
				got := endpointAwait(t, callbacks)
				if got.status != 100 || got.pending || got.err != nil || got.result.Err != nil || got.result.Count != 0 {
					t.Fatalf("matched downstream 100 outcome after unrelated responses = %+v; want local suppression", got)
				}
				requireEndpointUDPQuiet(t, source)
			}
			final := forwardReplyFixture{status: 200, localOnly: tc.local}
			if tc.wrongVia {
				final.upstreamVia = strings.Replace(vias[1], "z9hG4bK-upstream", "z9hG4bK-other", 1)
			}
			reply(final)
			got := endpointAwait(t, callbacks)
			if tc.editResponse {
				if got.status != 200 || !errors.Is(got.err, ErrInvalidTransaction) || got.pending || got.result.Count != 0 || got.result.Err != nil {
					t.Fatalf("changed upstream Via transport = %+v; want rejection before sending", got)
				}
				got = endpointAwait(t, callbacks)
			}
			if got.status != 200 || got.pending || got.result.Err != nil {
				t.Fatalf("stateful forwarding submission = %+v", got)
			}
			if tc.wrong || tc.retire || tc.wrongVia {
				if !errors.Is(got.err, ErrInvalidTransaction) || got.result.Count != 0 {
					t.Fatalf("unpaired response = %+v; want transaction refusal", got)
				}
				requireEndpointUDPQuiet(t, source)
			} else if tc.local {
				if got.err != nil || got.result.Count != 0 {
					t.Fatalf("local-only response = %+v; want successful local disposition", got)
				}
				requireEndpointUDPQuiet(t, source)
			} else {
				if got.err != nil {
					t.Fatal(got.err)
				}
				response := checkForwardedUpstreamResponse(t, source, ingress, got.result)
				requireForwardValues(t, response, "Via", originalVias...)
				requireForwardValues(t, response, "Record-Route", "<sip:proxy-one.example.test;lr>")
				requireForwardValues(t, response, "X-Forward-Trace", "downstream")
				if tc.editResponse {
					requireEndpointUDPQuiet(t, source)
				}
			}
		})
	}
}

func checkForwardedUpstreamResponse(t *testing.T, peer *net.UDPConn, ingress *Transport, result TransportSendResult) *sip.Message {
	t.Helper()
	wire, from := readEndpointUDPTest(t, peer)
	requireStatelessPositiveCount(t, result, wire)
	response := parseInviteACKFixture(t, wire)
	if from != ingress.LocalAddr() || response.StatusCode() != 200 || !bytes.Equal(response.Body().Bytes(), []byte{'r', 0, 'x'}) {
		t.Fatalf("forwarded response from %v = %q; want success, counted body and source %v", from, wire, ingress.LocalAddr())
	}
	requireForwardValues(t, response, "Call-ID", "forward@example.test")
	requireForwardValues(t, response, "CSeq", "37 OPTIONS")
	requireForwardValues(t, response, "To", "\"Service\" <sip:service@example.test>;tag=downstream-answer")
	return response
}

func TestForwardStatefulInviteResponseUsesInviteServerLane(t *testing.T) {
	e, received := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
	ingress := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	egress := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	source := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	destination := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peer := udpEndpointTestAddr(destination)
	wire := fmt.Appendf(nil, "INVITE sip:%s SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP %s;branch=z9hG4bK-invite-upstream;rport\r\n"+
		"From: <sip:caller@example.test>;tag=caller\r\nTo: <sip:service@example.test>\r\n"+
		"Call-ID: forward-invite@example.test\r\nCSeq: 37 INVITE\r\nMax-Forwards: 4\r\n"+
		"Contact: <sip:caller@example.test>\r\nContent-Length: 0\r\n\r\n",
		peer, udpEndpointTestAddr(source))
	in := forwardReceiveFixture(t, source, ingress, received, wire)
	originalVias := inviteACKValues(in.Message(), "Via")
	upstream, err := e.NewInviteServerTransaction(in, InviteServerOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(upstream.Release)
	if err := upstream.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	trying, from := readEndpointUDPTest(t, source)
	if response := parseInviteACKFixture(t, trying); response.StatusCode() != 100 || from != ingress.LocalAddr() {
		t.Fatalf("local INVITE Trying came from %v: %q", from, trying)
	}

	out, err := e.PrepareForwardRequest(in, ForwardRequestOptions{Upstream: upstream})
	if err != nil {
		t.Fatal(err)
	}
	releaseForwardDraft(t, out)
	client, err := e.NewInviteClientTransaction(out, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Release)
	type forwarded struct {
		result  TransportSendResult
		pending bool
		err     error
	}
	events := make(chan forwarded, 4)
	_, _, err = client.SendInvite(t.Context(), out, egress, peer, InviteClientOptions{OnResponse: func(_ *Transaction, in *ReceiveContext) {
		result, pending, err := e.SendForwardResponse(t.Context(), in, upstream)
		events <- forwarded{result, pending, err}
	}})
	if err != nil {
		t.Fatal(err)
	}
	downstream, _ := readEndpointUDPTest(t, destination)
	request := parseInviteACKFixture(t, downstream)
	for _, status := range []int{180, 200} {
		reply := forwardReplyFixture{status: status}.encode(t, request)
		reply = bytes.Replace(reply, []byte("Content-Type: text/plain"), []byte("Contact: <sip:service@example.test>\r\nContent-Type: text/plain"), 1)
		writeEndpointUDPTest(t, destination, egress.LocalAddr(), reply)
		got := endpointAwait(t, events)
		if got.err != nil || got.pending {
			t.Fatalf("forwarded INVITE status %d submission = %+v", status, got)
		}
		replyWire, sender := readEndpointUDPTest(t, source)
		requireStatelessPositiveCount(t, got.result, replyWire)
		response := parseInviteACKFixture(t, replyWire)
		if response.StatusCode() != status || sender != ingress.LocalAddr() {
			t.Fatalf("upstream INVITE status %d from %v: %q", status, sender, replyWire)
		}
		requireForwardValues(t, response, "Via", originalVias...)
		requireForwardValues(t, response, "Call-ID", "forward-invite@example.test")
		requireForwardValues(t, response, "CSeq", "37 INVITE")
	}
	if got := upstream.Info().State; got != TransactionAccepted {
		t.Fatalf("upstream INVITE state = %v; want Accepted", got)
	}
}

func TestForwardRequestBindsOnlyOriginalUpstreamViaProtocol(t *testing.T) {
	e, received := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
	ingress := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	source := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	via := fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=z9hG4bK-bind-original;rport\r\n", udpEndpointTestAddr(source))
	const target = "sip:service@example.test"
	original := forwardReceiveFixture(t, source, ingress, received, forwardRequestFixture(target, via, "9", false))
	// Save both receive contexts before transaction matching can absorb the second.
	different := forwardReceiveFixture(t, source, ingress, received,
		forwardRequestFixture(target, strings.Replace(via, "/UDP ", "/TCP ", 1), "9", false))
	requireForwardValues(t, original.Message(), "CSeq", "37 OPTIONS")
	requireForwardValues(t, different.Message(), "CSeq", "37 OPTIONS")
	requireForwardValues(t, original.Message(), "Call-ID", "forward@example.test")
	requireForwardValues(t, different.Message(), "Call-ID", "forward@example.test")
	originalVias := inviteACKValues(original.Message(), "Via")
	differentVias := inviteACKValues(different.Message(), "Via")
	if len(originalVias) != 1 || len(differentVias) != 1 ||
		strings.Replace(originalVias[0], "/UDP ", "/TCP ", 1) != differentVias[0] {
		t.Fatalf("receive fixtures = %q and %q; want only a protocol difference", originalVias, differentVias)
	}

	upstream, err := e.NewServerTransaction(original, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(upstream.Release)
	if err := upstream.FeedRequest(original); err != nil {
		t.Fatal(err)
	}
	out, err := e.PrepareForwardRequest(different, ForwardRequestOptions{Upstream: upstream})
	if out != nil || !errors.Is(err, ErrInvalidTransaction) {
		if out != nil {
			out.Release()
		}
		t.Fatalf("bind context with different Via protocol = %v, %v; want invalid transaction", out, err)
	}
	out, err = e.PrepareForwardRequest(original, ForwardRequestOptions{Upstream: upstream})
	if err != nil {
		t.Fatal(err)
	}
	releaseForwardDraft(t, out)
	requireEndpointUDPQuiet(t, source)
}
