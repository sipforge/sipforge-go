package endpoint

import (
	"bytes"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

const inviteACKTestOrigin = "Digest username=\"fixture-origin\", realm=\"origin.example.test\", nonce=\"public-origin\", " +
	"uri=\"sip:service@example.test\", response=\"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff\", algorithm=SHA-256"

const inviteACKTestProxy = "Digest username=\"fixture-proxy\", realm=\"proxy.example.test\", nonce=\"public-proxy\", " +
	"uri=\"sip:service@example.test\", response=\"ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100\", algorithm=SHA-256"

const inviteACKTestSent = "INVITE sip:service@example.test;transport=udp SIP/2.0\r\n" +
	"v: SIP/2.0/UDP client.example.test:5091;branch=z9hG4bK-ack-first;rport\r\n" +
	"Via: SIP/2.0/UDP other.example.test:5092;branch=z9hG4bK-ack-second\r\n" +
	"Max-Forwards: 47\r\n" +
	"f: Alice <sip:alice@example.test>;tag=origin-tag\r\n" +
	"To: Service <sip:service@example.test>\r\n" +
	"i: ack-identity@example.test\r\n" +
	"CSeq: 37 INVITE\r\n" +
	"Route: <sip:first.example.test;lr>, <sip:second.example.test;lr>\r\n" +
	"Authorization: " + inviteACKTestOrigin + "\r\n" +
	"Proxy-Authorization: " + inviteACKTestProxy + "\r\n" +
	"Authorization: Bearer public-opaque.fixture\r\n" +
	"Contact: <sip:alice@client.example.test>\r\n" +
	"Content-Type: text/plain\r\nContent-Length: 3\r\n\r\nx\x00y"

const inviteACKTestFailure = "SIP/2.0 486 Busy Here\r\n" +
	"Via: SIP/2.0/UDP client.example.test:5091;branch=z9hG4bK-ack-first;received=127.0.0.1;rport=5091\r\n" +
	"From: Alice <sip:alice@example.test>;tag=origin-tag\r\n" +
	"To: Service <sip:service@example.test>;tag=failure-tag\r\n" +
	"Call-ID: ack-identity@example.test\r\n" +
	"CSeq: 37 INVITE\r\nContent-Length: 0\r\n\r\n"

func parseInviteACKFixture(t *testing.T, wire []byte) *sip.Message {
	t.Helper()
	m, err := sip.Parse(wire)
	if err != nil {
		t.Fatalf("parse INVITE ACK fixture: %v", err)
	}
	return m
}

func inviteACKValues(m MessageView, name string) []string {
	var values []string
	for i := range m.HeaderCount() {
		row, _ := m.HeaderAt(i)
		if strings.EqualFold(string(row.Name()), name) {
			values = append(values, string(row.Value()))
		}
	}
	return values
}

func requireInviteACKIdentity(t *testing.T, ack, sent, failure *sip.Message) {
	t.Helper()
	if !ack.IsRequest() || ack.Method().Kind() != sip.MethodAck {
		t.Fatalf("failure acknowledgement method = %q; want ACK", ack.Method().Token())
	}
	if got, want := preparedCSeq(t, ack), preparedCSeq(t, sent); got != want {
		t.Errorf("ACK CSeq number = %d; want %d", got, want)
	}
	wantTarget, err := sent.RequestTargetText()
	if err != nil {
		t.Fatalf("read transmitted INVITE target: %v", err)
	}
	gotTarget, err := ack.RequestTargetText()
	if err != nil || !bytes.Equal(gotTarget, wantTarget) {
		t.Errorf("ACK target = %q, %v; want %q", gotTarget, err, wantTarget)
	}

	sentVia := inviteACKValues(sent, "Via")
	if len(sentVia) == 0 {
		t.Fatal("INVITE fixture lacks a top Via")
	}
	if got := inviteACKValues(ack, "Via"); !slices.Equal(got, sentVia[:1]) {
		t.Errorf("ACK Via values = %q; want exactly %q", got, sentVia[0])
	}
	for _, name := range []string{"From", "Call-ID", "Route", "Authorization", "Proxy-Authorization"} {
		if got, want := inviteACKValues(ack, name), inviteACKValues(sent, name); !slices.Equal(got, want) {
			t.Errorf("ACK %s values = %q; want %q", name, got, want)
		}
	}
	if got, want := inviteACKValues(ack, "To"), inviteACKValues(failure, "To"); !slices.Equal(got, want) {
		t.Errorf("ACK To values = %q; want %q", got, want)
	}
	if got := preparedTag(t, ack, sip.HeaderTo); got != "failure-tag" {
		t.Errorf("ACK To tag = %q; want failure-tag", got)
	}
	if got := inviteACKValues(ack, "Max-Forwards"); len(got) != 1 {
		t.Errorf("ACK Max-Forwards values = %q; want one field", got)
	}
	if body := ack.Body(); body != nil && len(body.Bytes()) != 0 {
		t.Errorf("ACK body length = %d; want zero", len(body.Bytes()))
	}
}

func TestInviteFailureACKBuildsAnIndependentUnsentRequest(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	sentWire, failureWire := []byte(inviteACKTestSent), []byte(inviteACKTestFailure)
	sent := parseInviteACKFixture(t, sentWire)
	failure := parseInviteACKFixture(t, failureWire)

	ack, err := e.NewInviteFailureACK(sent, failure)
	if err != nil || ack == nil || ack.Message() == nil {
		t.Fatalf("NewInviteFailureACK = %v, %v", ack, err)
	}
	t.Cleanup(ack.Release)
	if _, selected := ack.Destination(); selected || ack.Transport() != nil {
		t.Fatal("standalone ACK preparation selected a transport or destination")
	}
	if len(inviteACKValues(sent, "Via")) != 2 || len(inviteACKValues(sent, "Route")) != 2 ||
		len(inviteACKValues(sent, "Authorization")) != 2 || len(inviteACKValues(sent, "Proxy-Authorization")) != 1 {
		t.Fatal("INVITE fixture lost one of its repeated or credential rows")
	}
	clear(sentWire)
	clear(failureWire)

	wantSent := parseInviteACKFixture(t, []byte(inviteACKTestSent))
	wantFailure := parseInviteACKFixture(t, []byte(inviteACKTestFailure))
	requireInviteACKIdentity(t, ack.Message(), wantSent, wantFailure)

	wire := encodePrepared(t, ack.Message())
	_, body, found := bytes.Cut(wire, []byte("\r\n\r\n"))
	if !found || len(body) != 0 {
		t.Fatalf("encoded ACK has %d body bytes or lacks its header terminator", len(body))
	}
	requireInviteACKIdentity(t, parseInviteACKFixture(t, wire),
		parseInviteACKFixture(t, encodePrepared(t, wantSent)), parseInviteACKFixture(t, encodePrepared(t, wantFailure)))
}

func TestInviteFailureACKRejectsInvalidInputs(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	for _, tc := range []struct {
		name    string
		sent    string
		failure string
	}{
		{name: "missing-invite", failure: inviteACKTestFailure},
		{name: "missing-response", sent: inviteACKTestSent},
		{name: "sent-response", sent: inviteACKTestFailure, failure: inviteACKTestFailure},
		{name: "failure-is-request", sent: inviteACKTestSent, failure: inviteACKTestSent},
		{name: "provisional", sent: inviteACKTestSent, failure: strings.Replace(inviteACKTestFailure, "486 Busy Here", "180 Ringing", 1)},
		{name: "success", sent: inviteACKTestSent, failure: strings.Replace(inviteACKTestFailure, "486 Busy Here", "200 OK", 1)},
		{name: "other-branch", sent: inviteACKTestSent, failure: strings.Replace(inviteACKTestFailure, "z9hG4bK-ack-first", "z9hG4bK-other", 1)},
		{name: "other-cseq-method", sent: inviteACKTestSent, failure: strings.Replace(inviteACKTestFailure, "37 INVITE", "37 OPTIONS", 1)},
		{name: "missing-response-to", sent: inviteACKTestSent, failure: strings.Replace(inviteACKTestFailure, "To: Service <sip:service@example.test>;tag=failure-tag\r\n", "", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent *sip.Message
			var failure MessageView
			if tc.sent != "" {
				sent = parseInviteACKFixture(t, []byte(tc.sent))
			}
			if tc.failure != "" {
				failure = parseInviteACKFixture(t, []byte(tc.failure))
			}
			ack, err := e.NewInviteFailureACK(sent, failure)
			if ack != nil {
				ack.Release()
			}
			if ack != nil || err == nil {
				t.Fatalf("invalid input returned ACK %v and error %v", ack, err)
			}
		})
	}
}

func inviteACKFailureWire(t *testing.T, sent *sip.Message) []byte {
	t.Helper()
	value := func(name string) string {
		values := inviteACKValues(sent, name)
		if len(values) == 0 {
			t.Fatalf("sent INVITE lacks %s", name)
		}
		return values[0]
	}
	return fmt.Appendf(nil, "SIP/2.0 486 Busy Here\r\nVia: %s\r\nFrom: %s\r\n"+
		"To: %s;tag=failure-tag\r\nCall-ID: %s\r\nCSeq: %s\r\nContent-Length: 0\r\n\r\n",
		value("Via"), value("From"), value("To"), value("Call-ID"), value("CSeq"))
}

func TestInviteFailureACKUsesTransmittedCredentialsAndOriginalFlow(t *testing.T) {
	for _, network := range []string{"udp4", "tcp4"} {
		t.Run(network, func(t *testing.T) {
			e := newEndpointTest(t, Config{
				EnableTransactions: true,
				TransactionTimers:  TransactionTimers{T1: 2 * time.Second, T2: 4 * time.Second},
			})
			t.Cleanup(func() { _ = e.Close() })
			origin := preparationHeader(t, "Authorization", []byte(inviteACKTestOrigin))
			proxy := preparationHeader(t, "Proxy-Authorization", []byte(inviteACKTestProxy))
			registerEndpointDispatchTest(t, e, Module{
				Name: "invite-failure-ack-credential-fixture",
				TransmitRequest: func(out *SendContext) error {
					m := out.Message()
					if m.Method().Kind() != sip.MethodInvite {
						return nil
					}
					if err := m.AppendHeader(origin); err != nil {
						return err
					}
					return m.AppendHeader(proxy)
				},
			})

			var transport *Transport
			var selectedPeer netip.AddrPort
			var readWire func() []byte
			var writeWire func([]byte)
			if network == "udp4" {
				udp := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
				transport = startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
				selectedPeer = udpEndpointTestAddr(udp)
				local := transport.LocalAddr()
				readWire = func() []byte {
					wire, from := readEndpointUDPTest(t, udp)
					if from != local {
						t.Fatalf("packet source = %v; want original UDP endpoint %v", from, local)
					}
					return wire
				}
				writeWire = func(wire []byte) { writeEndpointUDPTest(t, udp, local, wire) }
			} else {
				listener := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
				addr := listener.Addr().(*net.TCPAddr).AddrPort()
				states := make(chan tcpStateObservation, 8)
				startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(states)})
				var err error
				transport, err = e.AcquireTCP(addr, TCPAcquireOptions{})
				if err != nil || transport == nil {
					t.Fatalf("acquire TCP for INVITE: %v, %v", transport, err)
				}
				t.Cleanup(transport.Release)
				conn := tcpEndpointRawAccept(t, listener)
				requireTCPState(t, states, TransportStateConnected, StreamOutbound)
				readWire = func() []byte { return readNonInviteClientStreamMessage(t, conn) }
				writeWire = func(wire []byte) { tcpEndpointRawWrite(t, conn, wire) }
			}

			out := preparationSend(t, e, RequestSpec{
				Method:     preparationMethod(t, []byte("INVITE")),
				TargetText: []byte("sip:service@example.test"),
				FromText:   []byte("<sip:caller@example.test>;tag=invite-failure-client"),
				ToText:     []byte("<sip:service@example.test>"),
				CallIDText: []byte("ack-flow@example.test"),
				CSeq:       37,
				HasCSeq:    true,
				TextBody:   []byte{'x', 0, 'y'},
			})
			t.Cleanup(func() {
				if out.Message() != nil {
					out.Release()
				}
			})
			for _, row := range []sip.Header{
				preparationHeader(t, "Via", []byte("SIP/2.0/UDP other.example.test:5092;branch=z9hG4bK-lower")),
				preparationHeader(t, "Route", []byte("<sip:first.example.test>")),
				preparationHeader(t, "Route", []byte("<sip:second.example.test;lr>")),
			} {
				if err := out.Message().AppendHeader(row); err != nil {
					t.Fatal(err)
				}
			}
			finalEvents := make(chan TransactionEvent, 4)
			tx, err := e.NewInviteClientTransaction(out, func(_ *Transaction, event TransactionEvent) {
				if event.State == TransactionCompleted {
					finalEvents <- event
				}
			})
			if err != nil || tx == nil {
				t.Fatalf("register INVITE: %v, %v", tx, err)
			}
			t.Cleanup(tx.Release)
			result, pending, err := tx.SendInvite(t.Context(), out, transport, selectedPeer, InviteClientOptions{})
			if err != nil || result.Err != nil || out.Message() != nil {
				t.Fatalf("send INVITE = %+v, pending %t, %v, caller still owns message %t", result, pending, err, out.Message() != nil)
			}

			sent := parseInviteACKFixture(t, readWire())
			if len(inviteACKValues(sent, "Via")) != 2 || len(inviteACKValues(sent, "Route")) != 2 ||
				!slices.Equal(inviteACKValues(sent, "Authorization"), []string{inviteACKTestOrigin}) ||
				!slices.Equal(inviteACKValues(sent, "Proxy-Authorization"), []string{inviteACKTestProxy}) {
				t.Fatal("transmitted INVITE lacks the two Via and Route rows or transmit-hook credentials")
			}
			if target, err := sent.RequestTargetText(); err != nil || string(target) != "sip:first.example.test" {
				t.Fatalf("sent INVITE target = %q, %v; want the strict route target", target, err)
			}
			reply := inviteACKFailureWire(t, sent)
			writeWire(reply)
			ack := parseInviteACKFixture(t, readWire())
			requireInviteACKIdentity(t, ack, sent, parseInviteACKFixture(t, reply))
			if final := endpointAwait(t, finalEvents); final.StatusCode != 486 || final.Err != nil {
				t.Fatalf("INVITE failure event = %+v; want matched 486 with acknowledged delivery", final)
			}
		})
	}
}
