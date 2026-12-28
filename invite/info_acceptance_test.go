package invite_test

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func readInfoRequest(t *testing.T, f *reinviteFixture) ([]byte, *sip.Message) {
	t.Helper()
	wire, request := sessionUDPRead(t, f.peer)
	if !request.IsRequest() || string(request.Method().Token()) != "INFO" ||
		sessionHeader(request, "Call-ID") != f.dialog || sessionHeader(request, "From") != f.local || sessionHeader(request, "To") != f.remote {
		t.Fatalf("expected in-dialog INFO, got %q", wire)
	}
	return wire, request
}

func readInfoResponse(t *testing.T, f *reinviteFixture, sequence, code int, priorProgress ...[]byte) ([]byte, *sip.Message) {
	t.Helper()
	deadline := time.Now().Add(sessionTestWait)
	seq := fmt.Sprintf("%d INFO", sequence)
	for {
		wire, response := sessionUDPReadUntil(t, f.peer, deadline)
		if slices.ContainsFunc(priorProgress, func(prior []byte) bool { return bytes.Equal(wire, prior) }) {
			continue
		}
		if sessionHeader(response, "CSeq") != seq || response.IsRequest() {
			t.Fatalf("expected response to %s, got %q", seq, wire)
		}
		if response.StatusCode() == code {
			return wire, response
		}
		if response.StatusCode() != 100 || code == 100 {
			t.Fatalf("response to %s = %q, want %d", seq, wire, code)
		}
	}
}

func addInfoHeader(t *testing.T, message *sip.Message, name, value string) {
	t.Helper()
	header, err := sip.NewGenericHeader([]byte(name), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	if err := message.AppendHeader(header); err != nil {
		t.Fatal(err)
	}
}

func TestInfoApplicationSendsCountedBodyAndReceivesFinal(t *testing.T) {
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 200 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{})
	key := f.session.Info().Dialog
	foreign := key
	foreign.RemoteTag = "untracked-info-branch"
	if out, err := f.session.PrepareInfo(foreign); err == nil || out != nil {
		if out != nil {
			out.Release()
		}
		t.Fatalf("PrepareInfo on foreign dialog = %v, %v", out, err)
	}
	out, err := f.session.PrepareInfo(key)
	if err != nil {
		t.Fatal(err)
	}
	addInfoHeader(t, out.Message(), "X-Application-Report", "sample-59")
	original := []byte{'a', 0, 'b', '\r', '\n', 0xff}
	typedBody, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, original)
	if err == nil {
		err = out.Message().SetBody(typedBody)
	}
	if err != nil {
		out.Release()
		t.Fatal(err)
	}
	completed := make(chan invite.InfoResult, 4)
	if err := f.session.SendInfo(t.Context(), out, func(_ *invite.Session, result invite.InfoResult) { completed <- result }); err != nil {
		out.Release()
		t.Fatal(err)
	}
	_, request := readInfoRequest(t, f)
	if sessionHeader(request, "X-Application-Report") != "sample-59" || sessionHeader(request, "Content-Type") != "application/octet-stream" ||
		sessionHeader(request, "Content-Length") != "6" || request.Body() == nil || !bytes.Equal(request.Body().Bytes(), original) {
		t.Fatalf("application INFO header/body differs after send: CSeq %q", sessionHeader(request, "CSeq"))
	}
	if _, _, present := request.FindHeaderByName([]byte("Info-Package"), nil, 0); present {
		t.Fatal("ordinary INFO added an Info-Package")
	}
	wrongContact := "sip:unapplied-info-contact@" + sessionPeerAddress(f.peer).String()
	f.send(t, reliableResponse(request, 100, "", "", "", ""))
	sessionNoEvent(t, completed)
	final := reliableResponse(request, 403, "", wrongContact, "X-Application-Result: denied\r\n", "")
	f.send(t, final)
	result := sessionEvent(t, completed)
	requireInfoResult(t, result, key, request, 403, "denied")
	f.send(t, final)

	next, err := f.session.PrepareInfo(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendInfo(t.Context(), next, func(_ *invite.Session, result invite.InfoResult) { completed <- result }); err != nil {
		next.Release()
		t.Fatal(err)
	}
	_, fresh := readInfoRequest(t, f)
	if freshTarget, oldTarget := infoRequestTarget(t, fresh), infoRequestTarget(t, request); freshTarget != oldTarget {
		t.Fatalf("INFO changed dialog target from %q to %q", oldTarget, freshTarget)
	}
	if sessionHeader(fresh, "CSeq") == sessionHeader(request, "CSeq") || sessionHeader(fresh, "Via") == sessionHeader(request, "Via") {
		t.Fatal("new INFO reused the first transaction identity")
	}
	f.send(t, reliableResponse(fresh, 200, "", "", "", ""))
	requireInfoResult(t, sessionEvent(t, completed), key, fresh, 200, "")
	sessionNoEvent(t, completed)
	sessionNoEvent(t, f.media)
	f.checkSession(t, key)
}

func infoRequestTarget(t *testing.T, request *sip.Message) string {
	t.Helper()
	value, err := request.RequestTargetText()
	if err != nil {
		t.Fatal(err)
	}
	return string(value)
}

func TestInfoApplicationReceivesOwnedRequestAndReplaysResponse(t *testing.T) {
	const sequence = sessionRequestSequence + 20
	incoming := make(chan invite.InfoEvent, 4)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 250 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnInfo: func(_ *invite.Session, event invite.InfoEvent) int {
			incoming <- event
			return 202
		},
	})
	key := f.session.Info().Dialog
	body := []byte{'x', 0, 'y', '\r', '\n', 0xff}
	fields := "Content-Type: application/octet-stream\r\nX-Application-Report: sample-peer\r\n"
	wire := f.request("INFO", "info-application-replay", sequence, fields, body)
	f.send(t, wire)
	first, response := readInfoResponse(t, f, sequence, 202)
	if response.Body() != nil && len(response.Body().Bytes()) != 0 {
		t.Fatalf("application INFO response carries unexpected body: %q", response.Body().Bytes())
	}
	event := sessionEvent(t, incoming)
	requireInfoEvent(t, event, key, sequence, body)
	f.send(t, wire)
	replay, _ := readInfoResponse(t, f, sequence, 202)
	if !bytes.Equal(first, replay) {
		t.Fatalf("INFO duplicate did not replay the exact response\nfirst %q\nrepeat %q", first, replay)
	}
	sessionNoEvent(t, incoming)
	sessionNoEvent(t, f.media)
	f.checkSession(t, key)
}

func infoCSeq(t *testing.T, request *sip.Message) uint32 {
	t.Helper()
	value := sessionHeader(request, "CSeq")
	sequence, method, found := strings.Cut(value, " ")
	var number uint32
	if !found || method != "INFO" {
		t.Fatalf("INFO CSeq = %q", value)
	}
	if _, err := fmt.Sscanf(sequence, "%d", &number); err != nil {
		t.Fatalf("INFO CSeq = %q: %v", value, err)
	}
	return number
}

func requireInfoResult(t *testing.T, result invite.InfoResult, key sipforge.DialogKey, request *sip.Message, code int, report string) {
	t.Helper()
	if result.Dialog != key || result.StatusCode != code || result.Err != nil || result.Response == nil {
		t.Fatalf("INFO result = %+v, want dialog %+v and SIP %d", result, key, code)
	}
	response, err := result.Response.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != code || sessionHeader(response, "CSeq") != sessionHeader(request, "CSeq") ||
		sessionHeader(response, "X-Application-Result") != report || sessionHeader(response, "Call-ID") != key.CallID {
		t.Fatalf("owned INFO response has status %d, CSeq %q, Call-ID %q, result %q", response.StatusCode(), sessionHeader(response, "CSeq"), sessionHeader(response, "Call-ID"), sessionHeader(response, "X-Application-Result"))
	}
}

func requireInfoEvent(t *testing.T, event invite.InfoEvent, key sipforge.DialogKey, sequence uint32, body []byte) {
	t.Helper()
	if event.Dialog != key || event.Request == nil {
		t.Fatalf("INFO request event = %+v, want dialog %+v", event, key)
	}
	request, err := event.Request.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if infoCSeq(t, request) != sequence || sessionHeader(request, "Call-ID") != key.CallID ||
		sessionHeader(request, "X-Application-Report") != "sample-peer" || sessionHeader(request, "Content-Type") != "application/octet-stream" ||
		request.Body() == nil || !bytes.Equal(request.Body().Bytes(), body) {
		t.Fatalf("owned incoming INFO request differs: CSeq %q", sessionHeader(request, "CSeq"))
	}
}
