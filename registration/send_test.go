package registration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const registrationTestTarget = "sip:registrar.example.test"

type registrationWireRequest struct {
	message *sip.Message
	wire    []byte
	cseq    uint32
	callID  string
	branch  string
}

func registrationTestRead(t *testing.T, f statefulRequestFixture) registrationWireRequest {
	t.Helper()
	wire, from := readEndpointUDPTest(t, f.first)
	if from != f.transport.LocalAddr() {
		t.Fatalf("REGISTER source = %v, want %v", from, f.transport.LocalAddr())
	}
	m, err := sip.Parse(wire)
	if err != nil || m.Method().Kind() != sip.MethodRegister {
		t.Fatalf("REGISTER wire = %q, parsed %v", wire, err)
	}
	callID, _ := preparedHeader(t, m, sip.HeaderCallID).CallID()
	via, _ := preparedHeader(t, m, sip.HeaderVia).Via()
	branch, _ := via.Branch()
	if len(callID) == 0 || !bytes.HasPrefix(branch, []byte("z9hG4bK")) {
		t.Fatalf("REGISTER identity Call-ID %q, branch %q", callID, branch)
	}
	return registrationWireRequest{message: m, wire: wire, cseq: preparedCSeq(t, m), callID: string(callID), branch: string(branch)}
}

func registrationTestReply(t *testing.T, f statefulRequestFixture, req registrationWireRequest, status int, reason, extra string) {
	t.Helper()
	wire := fmt.Appendf(nil, "SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s;tag=registrar\r\nCall-ID: %s\r\nCSeq: %d REGISTER\r\n%sContent-Length: 0\r\n\r\n",
		status, reason, preparedHeader(t, req.message, sip.HeaderVia).Value(),
		preparedHeader(t, req.message, sip.HeaderFrom).Value(),
		preparedHeader(t, req.message, sip.HeaderTo).Value(), req.callID, req.cseq, extra)
	writeEndpointUDPTest(t, f.first, f.transport.LocalAddr(), wire)
}

func registrationTestAdmit(t *testing.T, client *Client, out *sipforge.SendContext, options SendOptions) Submission {
	t.Helper()
	submission, err := client.Send(t.Context(), out, options)
	if err != nil || out.Message() != nil {
		t.Fatalf("admit REGISTER = %+v, %v, transferred %t", submission, err, out.Message() == nil)
	}
	return submission
}

type registrationTestEvent struct {
	client       *Client
	result       Result
	responseCode int
	terminal     bool
	token        string
	state        Info
}

func registrationTestCallbacks(events chan<- registrationTestEvent, token string) SendOptions {
	return SendOptions{
		OnTransaction: registrationTestResultRecorder(events, token, false),
		OnComplete:    registrationTestResultRecorder(events, token, true),
	}
}

func registrationTestResultRecorder(events chan<- registrationTestEvent, token string, terminal bool) func(*Client, Result) {
	return func(client *Client, result Result) {
		var status int
		if result.Response != nil {
			status = result.Response.StatusCode()
			result.Response = nil
		}
		events <- registrationTestEvent{client: client, result: result, responseCode: status, terminal: terminal, token: token, state: client.Info()}
	}
}

func TestRegistrationSequenceOwnershipAndCompletion(t *testing.T) {
	f := newStatefulRequestFixture(t, sipforge.TransactionTimers{
		T1: 150 * time.Millisecond, T2: 300 * time.Millisecond, T4: 100 * time.Millisecond, TD: 2 * time.Second,
	})
	f.installCandidates(t, f.first)
	client := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
	first := registrationTestPrepare(t, client, Update)
	second := registrationTestPrepare(t, client, Update)
	seq := preparedCSeq(t, first.Message())
	if preparedCSeq(t, second.Message()) != seq {
		t.Fatal("preparing multiple REGISTERs advanced CSeq")
	}
	firstRef, secondRef := first.Retain(), second.Retain()
	t.Cleanup(firstRef.Release)
	t.Cleanup(secondRef.Release)
	events := make(chan registrationTestEvent, 12)
	options := registrationTestCallbacks(events, "first")
	options.MaxRetransmissions = 1
	registrationTestAdmit(t, client, first, options)
	request := registrationTestRead(t, f)
	if request.cseq != seq || !client.Info().Busy {
		t.Fatalf("first wire CSeq %d, client %+v; want CSeq %d and busy", request.cseq, client.Info(), seq)
	}
	if _, err := client.Send(t.Context(), second, registrationTestCallbacks(events, "competing")); !errors.Is(err, ErrBusy) || second.Message() == nil {
		t.Fatalf("competing REGISTER = %v, caller retains reference %t", err, second.Message() != nil)
	}
	if err := client.Destroy(false); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy nonforced destroy = %v", err)
	}
	if firstRef.Message() == nil || secondRef.Message() != second.Message() {
		t.Fatal("admission or busy rejection consumed an independent reference")
	}
	registrationTestReply(t, f, request, 100, "Trying", "")
	f.drainIngress(t, f.first)
	endpointQuiet(t, events)
	replay := registrationTestRead(t, f)
	if !bytes.Equal(replay.wire, request.wire) {
		t.Fatalf("retransmission or competing wire differs: %q, original %q", replay.wire, request.wire)
	}
	wrong := request
	wrong.cseq++
	registrationTestReply(t, f, wrong, 200, "Wrong CSeq", "")
	wrong = request
	wrong.callID = "unrelated-registration@example.test"
	registrationTestReply(t, f, wrong, 200, "Wrong Call-ID", "")
	f.drainIngress(t, f.first)
	endpointQuiet(t, events)
	if !client.Info().Busy {
		t.Fatal("mismatched responses settled REGISTER")
	}

	const contacts = "Contact: <sip:other@example.test>;expires=28\r\nExpires: 8\r\n"
	registrationTestReply(t, f, request, 403, "Local Fixture Rejection", contacts)
	for i, terminal := range []bool{false, true} {
		got := endpointAwait(t, events)
		r := got.result
		if got.client != client || got.token != "first" || got.terminal != terminal || r.Code != 403 || r.Reason != "Local Fixture Rejection" ||
			r.Err != nil || r.CSeq != seq || got.responseCode != 403 || r.Unregister || len(r.Contacts) != 1 ||
			r.Expires != (Expiry{Seconds: 8, Present: true}) || terminal && got.state.Busy {
			t.Fatalf("callback %d = %+v, result %+v", i, got, r)
		}
	}
	if !client.IsLatest(seq) {
		t.Fatalf("completed CSeq %d absent from latest check: %+v", seq, client.Info())
	}
	if err := client.Reserve(second); err != nil {
		t.Fatal(err)
	}
	if !client.Info().Busy || client.IsLatest(seq) {
		t.Fatalf("reservation did not supersede preceding result: %+v", client.Info())
	}
	if err := client.DestroyIfLatest(seq); err == nil {
		t.Fatal("conditional destruction accepted superseded CSeq")
	}
	third := registrationTestPrepare(t, client, Unregister)
	if _, err := client.Send(t.Context(), third, registrationTestCallbacks(events, "unreserved")); !errors.Is(err, ErrBusy) || third.Message() == nil {
		t.Fatalf("unreserved draft submitted: %v, owns draft %t", err, third.Message() != nil)
	}
	registrationTestAdmit(t, client, second, registrationTestCallbacks(events, "reserved"))
	next := registrationTestRead(t, f)
	if next.cseq != seq+1 || next.callID != request.callID || next.branch == request.branch {
		t.Fatalf("next wire identity = %+v, first %+v", next, request)
	}
	registrationTestReply(t, f, next, 200, "OK", "")
	for _, terminal := range []bool{false, true} {
		got := endpointAwait(t, events)
		if got.client != client || got.token != "reserved" || got.terminal != terminal || got.result.CSeq != seq+1 || got.result.Code != 200 {
			t.Fatalf("reserved result = %+v", got)
		}
	}
	if err := client.DestroyIfLatest(seq + 1); err != nil || !client.Info().Destroyed {
		t.Fatalf("conditional destruction at current CSeq = %v, info %+v", err, client.Info())
	}
	requireEndpointUDPQuiet(t, f.first)
	endpointQuiet(t, events)
}

func TestRegistrationInlineResolutionFailureEndsReservation(t *testing.T) {
	f := newStatefulRequestFixture(t, sipforge.TransactionTimers{})
	cause := errors.New("registration fixture resolver failure")
	if err := f.endpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		complete(nil, cause)
	}); err != nil {
		t.Fatal(err)
	}
	client := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
	out := registrationTestPrepare(t, client, Update)
	seq := preparedCSeq(t, out.Message())
	if err := client.Reserve(out); err != nil {
		t.Fatal(err)
	}
	events := make(chan registrationTestEvent, 4)
	options := registrationTestCallbacks(events, "resolution failure")
	observe := options.OnTransaction
	options.OnTransaction = func(r *Client, result Result) {
		if out.Message() != nil {
			t.Error("inline observer saw caller-owned request after admission")
		}
		observe(r, result)
	}
	submission := registrationTestAdmit(t, client, out, options)
	if !submission.Inline || submission.Code != 503 || !errors.Is(submission.Err, cause) || submission.Reason == "" {
		t.Fatalf("inline accepted resolution = %+v", submission)
	}
	for i, terminal := range []bool{false, true} {
		select {
		case got := <-events:
			if got.terminal != terminal || got.token != "resolution failure" || got.client != client || got.result.Code != 503 ||
				got.responseCode != 0 || !errors.Is(got.result.Err, cause) || got.result.Reason == "" {
				t.Fatalf("inline callback %d = %+v", i, got)
			}
		default:
			t.Fatalf("callback %d was absent when Send returned", i)
		}
	}
	if got := client.Info(); got.Busy {
		t.Fatalf("inline resolution failure left client busy: %+v", got)
	}
	retry := registrationTestPrepare(t, client, Update)
	if preparedCSeq(t, retry.Message()) != seq {
		t.Fatalf("resolution failure allocated wire CSeq %d, originally %d", preparedCSeq(t, retry.Message()), seq)
	}
	requireEndpointUDPQuiet(t, f.first)
	endpointQuiet(t, events)
}

func TestRegistrationReceivedAndLocal408(t *testing.T) {
	f := newStatefulRequestFixture(t, sipforge.TransactionTimers{
		T1: time.Second, T2: time.Second, TD: 180 * time.Millisecond, T4: 100 * time.Millisecond,
	})
	f.installCandidates(t, f.first)
	events := make(chan registrationTestEvent, 8)
	silent := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
	registrationTestAdmit(t, silent, registrationTestPrepare(t, silent, Update), SendOptions{
		OnComplete: registrationTestResultRecorder(events, "silent", true),
	})
	first := registrationTestRead(t, f)
	replying := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
	registrationTestAdmit(t, replying, registrationTestPrepare(t, replying, Unregister), registrationTestCallbacks(events, "replying"))
	second := registrationTestRead(t, f)
	if second.callID == first.callID {
		t.Fatalf("two registration clients share Call-ID %q", first.callID)
	}
	registrationTestReply(t, f, second, 408, "Fixture Timeout", "")
	seen := make(map[string]bool)
	for remaining := 2; remaining != 0; remaining-- {
		got := endpointAwait(t, events)
		if !got.terminal || got.result.Code != 408 || got.result.Err != nil || got.state.Busy {
			t.Fatalf("408 result = %+v", got)
		}
		if seen[got.token] {
			t.Fatalf("operation %q reported a second terminal result", got.token)
		}
		seen[got.token] = true
		switch got.token {
		case "silent":
			if got.client != silent || got.result.CSeq != first.cseq || got.responseCode != 0 || got.result.Unregister {
				t.Fatalf("silent 408 outcome = %+v", got)
			}
		case "replying":
			if got.client != replying || got.result.CSeq != second.cseq || got.responseCode != 408 || got.result.Reason != "Fixture Timeout" || !got.result.Unregister {
				t.Fatalf("received 408 outcome = %+v", got)
			}
		default:
			t.Fatalf("unknown result closure = %+v", got)
		}
	}
	requireEndpointUDPQuiet(t, f.first)
	endpointQuiet(t, events)
}

func TestRegistrationDestroySuppressesPendingCallbacks(t *testing.T) {
	f := newStatefulRequestFixture(t, sipforge.TransactionTimers{
		T1: time.Second, T2: time.Second, TD: 2 * time.Second, T4: 100 * time.Millisecond,
	})
	f.installCandidates(t, f.first)
	client := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
	events := make(chan registrationTestEvent, 5)
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), registrationTestCallbacks(events, "suppressed"))
	wire := registrationTestRead(t, f)
	if err := client.Destroy(false); !errors.Is(err, ErrBusy) || client.Info().Destroyed {
		t.Fatalf("nonforced destroy = %v, info %+v", err, client.Info())
	}
	if err := client.Destroy(true); err != nil || !client.Info().Destroyed {
		t.Fatalf("force destroy = %v, info %+v", err, client.Info())
	}
	registrationTestReply(t, f, wire, 200, "OK", "")
	f.drainIngress(t, f.first)
	if got := client.Info(); got.Busy || !got.Destroyed {
		t.Fatalf("destroyed client after accepted result = %+v", got)
	}
	endpointQuiet(t, events)
	requireEndpointUDPQuiet(t, f.first)
}

func TestRegistrationReservedUnregisterAfterDestroy(t *testing.T) {
	f := newStatefulRequestFixture(t, sipforge.TransactionTimers{
		T1: time.Second, T2: time.Second, TD: 2 * time.Second, T4: 100 * time.Millisecond,
	})
	f.installCandidates(t, f.first)
	events := make(chan registrationTestEvent, 5)
	for _, mode := range []Mode{Update, Unregister} {
		client := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
		out := registrationTestPrepare(t, client, mode)
		if err := client.Reserve(out); err != nil {
			t.Fatal(err)
		}
		if err := client.Destroy(true); err != nil {
			t.Fatal(err)
		}
		if mode == Update {
			if _, err := client.Send(t.Context(), out, registrationTestCallbacks(events, "canceled")); !errors.Is(err, context.Canceled) || out.Message() == nil {
				t.Fatalf("positive reserved send after destruction = %v, caller owns %t", err, out.Message() != nil)
			}
			requireEndpointUDPQuiet(t, f.first)
			continue
		}
		registrationTestAdmit(t, client, out, registrationTestCallbacks(events, "reserved unregistration"))
		wire := registrationTestRead(t, f)
		if expires := registrationTestExpires(t, wire.message); expires != (Expiry{Present: true}) {
			t.Fatalf("reserved unregistration Expires = %+v", expires)
		}
		for _, contact := range registrationTestBindings(t, wire.message) {
			if contact.expires.Present && contact.expires.Seconds != 0 {
				t.Fatalf("reserved unregistration left positive Contact %+v", contact)
			}
		}
		registrationTestReply(t, f, wire, 200, "OK", "")
		f.drainIngress(t, f.first)
		if client.Info().Busy {
			t.Fatalf("destroyed client remained busy after reserved deregistration: %+v", client.Info())
		}
	}
	endpointQuiet(t, events)
	requireEndpointUDPQuiet(t, f.first)
}

func TestRegistrationSuccessfulUpdateKeepsNewerRemovalGeneration(t *testing.T) {
	f := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	const a, b = "sip:a@example.test", "sip:b@example.test"
	options.Contacts = registrationTestContacts(t, "<"+a+">", "<"+b+">")
	client := registrationTestNew(t, f.endpoint, options)
	if err := client.SetContacts(registrationTestContacts(t, "<"+b+">")...); err != nil {
		t.Fatal(err)
	}
	out := registrationTestPrepare(t, client, Update)
	events := make(chan registrationTestEvent, 3)
	registrationTestAdmit(t, client, out, SendOptions{
		OnComplete: registrationTestResultRecorder(events, "older update", true),
	})
	wire := registrationTestRead(t, f)
	zero := Expiry{Present: true}
	if got := registrationTestBindings(t, wire.message); !slices.Equal(got, []registrationTestBinding{
		{target: b}, {target: a, expires: zero},
	}) {
		t.Fatalf("older wire REGISTER Contact = %+v", got)
	}
	if err := client.SetContacts(registrationTestContacts(t, "<"+a+">", "<"+b+">")...); err != nil {
		t.Fatal(err)
	}
	if err := client.SetContacts(registrationTestContacts(t, "<"+b+">")...); err != nil {
		t.Fatal(err)
	}
	registrationTestReply(t, f, wire, 200, "OK", "")
	if got := endpointAwait(t, events); !got.terminal || got.result.Code != 200 || got.result.Err != nil {
		t.Fatalf("older update result = %+v", got)
	}
	next := registrationTestPrepare(t, client, Update)
	if got := registrationTestBindings(t, next.Message()); !slices.Equal(got, []registrationTestBinding{
		{target: b}, {target: a, expires: zero},
	}) {
		t.Fatalf("older success cleared a newer removal: %+v", got)
	}
}
