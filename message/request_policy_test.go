package message_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/message"
	"github.com/sipforge/sipforge-go/sip"
)

func messagePolicyEndpoint(t *testing.T) *sipforge.Endpoint {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true,
		TransactionTimers: sipforge.TransactionTimers{T1: 2 * time.Second}, ReferenceDiagnostics: &sipforge.ReferenceDiagnosticsOptions{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	return endpoint
}

func messagePolicyUDP(t *testing.T, endpoint *sipforge.Endpoint) *sipforge.Transport {
	t.Helper()
	transport, err := endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	return transport
}

type messagePolicyLink struct {
	sender, receiver *sipforge.Endpoint
	transport        *sipforge.Transport
	target           string
}

func newMessagePolicyLink(t *testing.T, reliable bool) messagePolicyLink {
	t.Helper()
	sender, receiver := messagePolicyEndpoint(t), messagePolicyEndpoint(t)
	if !reliable {
		peer := messagePolicyUDP(t, receiver)
		return messagePolicyLink{sender, receiver, messagePolicyUDP(t, sender), "sip:recipient@" + peer.LocalAddr().String()}
	}
	bind := netip.MustParseAddrPort("127.0.0.1:0")
	if _, err := sender.StartTCP(bind, sipforge.TCPListenerOptions{}); err != nil {
		t.Fatal(err)
	}
	listener, err := receiver.StartTCP(bind, sipforge.TCPListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	transport, err := sender.AcquireTCP(listener.LocalAddr(), sipforge.TCPAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	return messagePolicyLink{sender, receiver, transport, "sip:recipient@" + listener.LocalAddr().String() + ";transport=tcp"}
}

func messagePolicyMethod(t *testing.T, name string) sip.Method {
	t.Helper()
	method, err := sip.BorrowMethod([]byte(name))
	if err != nil {
		t.Fatal(err)
	}
	return method
}

func messagePolicyDraft(t *testing.T, endpoint *sipforge.Endpoint, target, callID string, text []byte) *sipforge.SendContext {
	t.Helper()
	draft, err := endpoint.NewRequest(sipforge.RequestSpec{Method: messagePolicyMethod(t, "MESSAGE"), TargetText: []byte(target),
		FromText: []byte("<sip:sender@example.test>"), ToText: []byte("<sip:recipient@example.test>"),
		CallIDText: []byte(callID), CSeq: 90, HasCSeq: true, TextBody: text})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if draft.Message() != nil {
			draft.Release()
		}
	})
	return draft
}

func TestMessageApplicationChecksCompleteWireSizeAndRouteKnowledge(t *testing.T) {
	link := newMessagePolicyLink(t, true)
	if !link.transport.Info().Reliable {
		t.Fatal("fixture did not establish a congestion-controlled first hop")
	}
	type delivered struct {
		wire []byte
		err  error
	}
	received := make(chan delivered, 1)
	ctx := t.Context()
	if _, err := link.receiver.RegisterModule(sipforge.Module{Name: "application-message-size", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		wire := bytes.Clone(in.FrameBytes())
		received <- delivered{wire, respondMessagePolicy(ctx, link.receiver, in, 200, nil)}
		return true
	}}); err != nil {
		t.Fatal(err)
	}
	// Dry-run one actual encoding to account for the endpoint's Via,
	// generated identifiers and managed body headers. Vary only a header's
	// padding so the Content-Length field has the same width in every case.
	veto := errors.New("application declined MESSAGE wire size")
	submit := func(t *testing.T, id, padding int, allow func(int) bool) ([]byte, messagePolicyFinal) {
		t.Helper()
		if padding < 1 {
			t.Fatalf("encoded baseline exceeded the requested size: padding %d", padding)
		}
		draft := messagePolicyDraft(t, link.sender, link.target, fmt.Sprintf("size-%02d@example.test", id), []byte("payload"))
		if err := draft.Message().AppendHeader(messagePolicyHeader(t, "X-Policy-Padding", strings.Repeat("x", padding))); err != nil {
			t.Fatal(err)
		}
		encoded := make(chan []byte, 1)
		final := link.send(t, draft, func(wire []byte) error {
			encoded <- bytes.Clone(wire)
			if !allow(len(wire)) {
				return veto
			}
			return nil
		})
		return awaitMessageValue(t, encoded), awaitMessageValue(t, final)
	}
	baseline, result := submit(t, 0, 1, func(int) bool { return false })
	if result.kind != sipforge.TransactionTransportFailure || !errors.Is(result.err, veto) {
		t.Fatalf("dry-run wire veto = %+v", result)
	}
	for i, test := range []struct {
		name              string
		size, minRouteMTU int
		allHopsSafe, want bool
	}{
		{"only first hop known at limit", 1300, 0, false, true},
		{"only first hop known above limit", 1301, 0, false, false},
		{"every hop congestion safe", 1301, 0, true, true},
		{"MTU below required margin", 1302, 1501, false, false},
		// The final accepted control also proves that the previous vetoed
		// request was absent from the same ordered TCP stream.
		{"MTU at required margin", 1301, 1501, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire, result := submit(t, i+1, 1+test.size-len(baseline), func(size int) bool {
				return size <= 1300 || test.allHopsSafe || test.minRouteMTU-size >= 200
			})
			if len(wire) != test.size || !bytes.HasPrefix(wire, []byte("MESSAGE ")) || !bytes.Contains(wire, []byte("Via: SIP/2.0/TCP ")) ||
				!bytes.HasSuffix(wire, []byte("\r\n\r\npayload")) {
				t.Fatalf("encoded check received unexpected MESSAGE of %d octets", len(wire))
			}
			if !test.want {
				if result.kind != sipforge.TransactionTransportFailure || !errors.Is(result.err, veto) || result.actual != 0 {
					t.Fatalf("size veto = %+v", result)
				}
				select {
				case got := <-received:
					t.Fatalf("receiver got %d octets from a vetoed request", len(got.wire))
				default:
				}
				return
			}
			assertMessagePolicyResponse(t, result, 200)
			if got := awaitMessageValue(t, received); got.err != nil || !bytes.Equal(got.wire, wire) {
				t.Fatalf("admitted %d octets, receiver got %d: %v", len(wire), len(got.wire), got.err)
			}
		})
	}
}

func TestMessageApplicationSuppressesCompositionAfterReceived415(t *testing.T) {
	link := newMessagePolicyLink(t, false)
	type seenRequest struct {
		media sip.MediaType
		err   error
	}
	received := make(chan seenRequest, 2)
	ctx := t.Context()
	statusHeader := messagePolicyHeader(t, "Accept", "text/plain")
	if _, err := link.receiver.RegisterModule(sipforge.Module{Name: "application-composition-rejection", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		request, err := in.Message().Clone()
		if err != nil {
			received <- seenRequest{err: err}
			return true
		}
		media := request.Body().MediaType()
		status, headers := 200, []sip.Header(nil)
		if string(media.Type)+"/"+string(media.Subtype) == message.CompositionMediaType {
			status, headers = 415, []sip.Header{statusHeader}
		}
		received <- seenRequest{media, respondMessagePolicy(ctx, link.receiver, in, status, headers)}
		return true
	}}); err != nil {
		t.Fatal(err)
	}
	suppressed := make(map[string]bool)
	attempts := 0
	recordActivity := func(recipient string) <-chan messagePolicyFinal {
		if suppressed[recipient] {
			return nil
		}
		body, err := message.BuildCompositionBody(message.Composition{Active: true})
		if err != nil {
			t.Fatal(err)
		}
		attempts++
		draft := messagePolicyDraft(t, link.sender, recipient, fmt.Sprintf("activity-%d@example.test", attempts), nil)
		if err := draft.Message().SetBody(body); err != nil {
			t.Fatal(err)
		}
		return link.send(t, draft, nil)
	}
	final := recordActivity(link.target)
	if final == nil {
		t.Fatal("initial application activity was suppressed")
	}
	result := awaitMessageValue(t, final)
	assertMessagePolicyResponse(t, result, 415)
	if got := awaitMessageValue(t, received); got.err != nil || string(got.media.Type)+"/"+string(got.media.Subtype) != message.CompositionMediaType {
		t.Fatalf("rejected activity content = %+v, err %v", got.media, got.err)
	}
	if result.actual == 415 {
		suppressed[link.target] = true
	}
	if next := recordActivity(link.target); next != nil {
		t.Fatal("application submitted composition after the peer rejected it")
	}
	other := strings.Replace(link.target, "sip:recipient@", "sip:other@", 1)
	if next := recordActivity(other); next != nil {
		assertMessagePolicyResponse(t, awaitMessageValue(t, next), 415)
		if got := awaitMessageValue(t, received); got.err != nil || string(got.media.Type)+"/"+string(got.media.Subtype) != message.CompositionMediaType {
			t.Fatalf("another recipient's activity = %+v, err %v", got.media, got.err)
		}
	} else {
		t.Fatal("one rejection suppressed activity to another recipient")
	}
	plain := messagePolicyDraft(t, link.sender, link.target, "text-after-415@example.test", []byte("application text remains permitted"))
	assertMessagePolicyResponse(t, awaitMessageValue(t, link.send(t, plain, nil)), 200)
	if got := awaitMessageValue(t, received); got.err != nil || string(got.media.Type) != "text" || string(got.media.Subtype) != "plain" {
		t.Fatalf("ordinary message after rejection = %+v, err %v", got.media, got.err)
	}
}

func messagePolicyHeader(t *testing.T, name, value string) sip.Header {
	t.Helper()
	header, _, err := sip.ParseHeaderValue([]byte(name), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	return header
}

type messagePolicyFinal struct {
	kind           sipforge.TransactionEventKind
	state          sipforge.TransactionState
	status, actual int
	err            error
}

func recordMessagePolicyFinal(queue chan<- messagePolicyFinal) sipforge.TransactionHandler {
	return func(_ *sipforge.Transaction, change sipforge.TransactionEvent) {
		outcome := messagePolicyFinal{kind: change.Kind, state: change.State, status: change.StatusCode, err: change.Err}
		if change.Receive != nil {
			outcome.actual = change.Receive.Message().StatusCode()
		}
		queue <- outcome
	}
}

func (link messagePolicyLink) send(t *testing.T, draft *sipforge.SendContext, validate func([]byte) error) <-chan messagePolicyFinal {
	t.Helper()
	final := make(chan messagePolicyFinal, 1)
	_, err := link.sender.SendStatefulRequest(t.Context(), draft, sipforge.StatefulRequestOptions{
		StatelessOptions: sipforge.StatelessOptions{Transport: link.transport}, ValidateEncodedRequest: validate,
	}, recordMessagePolicyFinal(final))
	if err != nil {
		t.Fatal(err)
	}
	return final
}

func assertMessagePolicyResponse(t *testing.T, result messagePolicyFinal, status int) {
	t.Helper()
	if result.kind != sipforge.TransactionReceive || result.status != status || result.actual != status || result.err != nil {
		t.Fatalf("native final outcome = %+v, want received %d", result, status)
	}
}

func respondMessagePolicy(ctx context.Context, endpoint *sipforge.Endpoint, in *sipforge.ReceiveContext, status int, headers []sip.Header) error {
	result, _, err := endpoint.RespondStateful(ctx, in, status, "", headers, nil, sipforge.StatefulResponseOptions{})
	return errors.Join(err, result.Err)
}

type messageDeliveryInterpretation struct {
	destinationAccepted, intermediaryAccepted bool
}

func interpretMessagePolicyResult(result messagePolicyFinal) messageDeliveryInterpretation {
	if result.kind != sipforge.TransactionReceive || result.err != nil {
		return messageDeliveryInterpretation{}
	}
	return messageDeliveryInterpretation{destinationAccepted: result.actual == 200, intermediaryAccepted: result.actual == 202}
}

type messageValiditySnapshot struct {
	received, expiry time.Time
	date, expires    string
	validityErr      error
}

func messagePolicyValidity(in *sipforge.ReceiveContext) messageValiditySnapshot {
	message := in.Message()
	snapshot := messageValiditySnapshot{received: in.ReceivedAt()}
	var expires sip.Header
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if bytes.EqualFold(row.WireName(), []byte("Date")) {
			snapshot.date = string(row.Value())
		}
		if row.Type() == sip.HeaderExpires {
			expires = row
		}
	}
	if expires.Type() != sip.HeaderExpires {
		return snapshot
	}
	seconds, valid := expires.NumericValue()
	if !valid {
		snapshot.validityErr = errors.New("invalid Expires")
		return snapshot
	}
	snapshot.expires = string(expires.Value())
	base := snapshot.received
	if snapshot.date != "" {
		base, snapshot.validityErr = http.ParseTime(snapshot.date)
	}
	if snapshot.validityErr == nil {
		snapshot.expiry = base.Add(time.Duration(seconds) * time.Second)
	}
	return snapshot
}

func TestMessageApplicationDeliveryAndExpiryPolicy(t *testing.T) {
	for _, test := range []struct {
		name, expires string
		status        int
		date          bool
		want          messageDeliveryInterpretation
	}{
		{"destination acceptance with Date", "60", 200, true, messageDeliveryInterpretation{destinationAccepted: true}},
		{"intermediary acceptance and receipt base", "60", 202, false, messageDeliveryInterpretation{intermediaryAccepted: true}},
		{"Date alone gives no expiry", "", 200, true, messageDeliveryInterpretation{destinationAccepted: true}},
		{"zero expires at receipt", "0", 200, false, messageDeliveryInterpretation{destinationAccepted: true}},
		{"zero with Date expires at Date", "0", 200, true, messageDeliveryInterpretation{destinationAccepted: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			link := newMessagePolicyLink(t, false)
			received := make(chan messageValiditySnapshot, 1)
			replied := make(chan error, 1)
			ctx := t.Context()
			if _, err := link.receiver.RegisterModule(sipforge.Module{Name: "application-message-validity", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
				received <- messagePolicyValidity(in)
				replied <- respondMessagePolicy(ctx, link.receiver, in, test.status, nil)
				return true
			}}); err != nil {
				t.Fatal(err)
			}
			draft := messagePolicyDraft(t, link.sender, link.target, "validity@example.test", []byte("validity sample"))
			sendTime := time.Now().UTC().Truncate(time.Second).Add(-30 * time.Second)
			var date string
			if test.date {
				date = sendTime.Format(http.TimeFormat)
				if err := draft.Message().AppendHeader(messagePolicyHeader(t, "Date", date)); err != nil {
					t.Fatal(err)
				}
			}
			if test.expires != "" {
				if err := draft.Message().AppendHeader(messagePolicyHeader(t, "Expires", test.expires)); err != nil {
					t.Fatal(err)
				}
			}
			final := link.send(t, draft, nil)
			request := awaitMessageValue(t, received)
			if err := awaitMessageValue(t, replied); err != nil {
				t.Fatal(err)
			}
			if request.date != date || request.expires != test.expires || request.received.IsZero() || request.validityErr != nil {
				t.Fatalf("received validity = %+v, want Date %q Expires %q", request, date, test.expires)
			}
			var wantExpiry time.Time
			switch {
			case test.expires == "0" && test.date:
				wantExpiry = sendTime
			case test.expires == "0":
				wantExpiry = request.received
			case test.expires == "60" && test.date:
				wantExpiry = sendTime.Add(time.Minute)
			case test.expires == "60":
				wantExpiry = request.received.Add(time.Minute)
			}
			if !request.expiry.Equal(wantExpiry) {
				t.Fatalf("expiry = %v, want %v", request.expiry, wantExpiry)
			}
			result := awaitMessageValue(t, final)
			assertMessagePolicyResponse(t, result, test.status)
			if got := interpretMessagePolicyResult(result); got != test.want {
				t.Fatalf("application interpreted %d as %+v, want %+v", test.status, got, test.want)
			}
		})
	}
}
