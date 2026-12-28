package routing_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

const (
	preparationOriginalTarget = "sip:callee.example.test;transport=udp"
	preparationStrictTarget   = "sip:strict.example.test:5071;transport=tcp;maddr=relay.example.test"
	preparationLooseRoute     = "<sip:next.example.test;lr>"
)

func TestRequestPreparationStrictRewriteIsStableAndRestores(t *testing.T) {
	m := newStrictPreparationRequest(t)
	var prep routing.RequestPreparation
	before := preparationWire(t, m)
	if restored, err := prep.Restore(); restored || err != nil {
		t.Fatalf("restore without prepare = (%t, %v)", restored, err)
	}

	selected := routing.Target{Host: "relay.example.test", ReferenceHost: "strict.example.test", Port: 5071, Transport: transport.TCP.Info()}
	selectorCalls := 0
	selector := func(hop routing.Target, ttl bool) (routing.Target, error) {
		selectorCalls++
		if ttl || hop != selected {
			t.Fatalf("transport selector received (%+v, TTL %t), want %+v without TTL", hop, ttl, selected)
		}
		return hop, nil
	}
	got, applied, err := prep.Prepare(m, routing.RequestOptions{}, selector)
	if err != nil || !applied || got != selected || prep.Rewrite() == nil || !prep.Rewrite().Intact() {
		t.Fatalf("first prepare = (%+v, %t, %v), want strict rewrite and %+v", got, applied, err, selected)
	}
	requirePreparedTarget(t, m, preparationStrictTarget)
	projection := preparationWire(t, m)
	looseIndex := strings.Index(string(projection), "Route: "+preparationLooseRoute+"\r\n")
	tailIndex := strings.Index(string(projection), "Route: <"+preparationOriginalTarget+">\r\n")
	if looseIndex < 0 || tailIndex <= looseIndex {
		t.Fatalf("strict projection did not preserve the loose Route and original target: %q", projection)
	}
	edit := prep.Rewrite()
	got, applied, err = prep.Prepare(m, routing.RequestOptions{}, selector)
	if err != nil || applied || got != selected || prep.Rewrite() != edit ||
		selectorCalls != 2 || !bytes.Equal(preparationWire(t, m), projection) {
		t.Fatalf("repeated prepare = (%+v, %t, %v) with %d selector calls", got, applied, err, selectorCalls)
	}
	other := newStrictPreparationRequest(t)
	if _, applied, err := prep.Prepare(other, routing.RequestOptions{}, selector); applied ||
		!errors.Is(err, routing.ErrRouteChanged) || prep.Rewrite() != edit ||
		!bytes.Equal(preparationWire(t, other), before) || selectorCalls != 2 {
		t.Fatalf("prepare on a different message = (%t, %v) with %d selector calls", applied, err, selectorCalls)
	}

	header, err := sip.NewGenericHeader([]byte("X-Route-Test"), []byte("survives restore"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AppendHeader(header); err != nil {
		t.Fatal(err)
	}
	if restored, err := prep.Restore(); !restored || err != nil || prep.Rewrite() != nil {
		t.Fatalf("restore after strict prepare = (%t, %v)", restored, err)
	}
	requirePreparedTarget(t, m, preparationOriginalTarget)
	restored := preparationWire(t, m)
	if !bytes.Contains(restored, []byte("Route: <"+preparationStrictTarget+">;position=first\r\nRoute: "+preparationLooseRoute+"\r\n")) ||
		!bytes.Contains(restored, []byte("X-Route-Test: survives restore\r\n")) {
		t.Fatalf("restore failed to reproduce the ordered Routes or preserve the independent edit: %q", restored)
	}
	if restored, err := prep.Restore(); restored || err != nil {
		t.Fatalf("repeated restore = (%t, %v)", restored, err)
	}
}

func TestRequestPreparationRejectsTransportBeforeEditingAndDiscardsStaleRewrite(t *testing.T) {
	m := newStrictPreparationRequest(t)
	var prep routing.RequestPreparation
	before := preparationWire(t, m)
	rejected := errors.New("test rejected the selected transport")
	if _, applied, err := prep.Prepare(m, routing.RequestOptions{}, func(routing.Target, bool) (routing.Target, error) {
		if !bytes.Equal(preparationWire(t, m), before) {
			t.Fatal("request was edited before transport validation")
		}
		return routing.Target{}, rejected
	}); applied || !errors.Is(err, rejected) || prep.Rewrite() != nil ||
		!bytes.Equal(preparationWire(t, m), before) {
		t.Fatalf("rejected transport produced (%t, %v) or edited the request", applied, err)
	}

	if _, applied, err := prep.Prepare(m, routing.RequestOptions{}, nil); err != nil || !applied {
		t.Fatalf("retry prepare = (%t, %v)", applied, err)
	}
	index, _, ok := m.FindHeaderByType(sip.HeaderRoute, 0)
	if !ok {
		t.Fatal("prepared request has no remaining Route row")
	}
	rows, err := sip.ParseHeaderList(nil, []byte("Route: <sip:changed-route.example.test;lr>\r\n"), sip.HeaderListOptions{StopOnError: true})
	if err != nil || len(rows) != 1 {
		t.Fatalf("parse test route = (%v, %v)", rows, err)
	}
	if err := m.ReplaceHeader(index, rows[0]); err != nil {
		t.Fatal(err)
	}
	edited := preparationWire(t, m)
	if _, applied, err := prep.Prepare(m, routing.RequestOptions{}, func(routing.Target, bool) (routing.Target, error) {
		t.Fatal("stale prepare reached transport selection")
		return routing.Target{}, nil
	}); applied || !errors.Is(err, routing.ErrRouteChanged) || !bytes.Equal(preparationWire(t, m), edited) {
		t.Fatalf("prepare after user edit = (%t, %v) or changed the edited message", applied, err)
	}
	if restored, err := prep.Restore(); restored || !errors.Is(err, routing.ErrRouteChanged) ||
		prep.Rewrite() != nil || !bytes.Equal(preparationWire(t, m), edited) {
		t.Fatalf("restore after user edit = (%t, %v) or changed the edited message", restored, err)
	}
	if restored, err := prep.Restore(); restored || err != nil {
		t.Fatalf("restore after discarding stale edit = (%t, %v)", restored, err)
	}
}

func newStrictPreparationRequest(t *testing.T) *sip.Message {
	t.Helper()
	wire := "OPTIONS " + preparationOriginalTarget + " SIP/2.0\r\n" +
		"Via: SIP/2.0/TCP 192.0.2.1:5060;branch=z9hG4bK-prepare\r\n" +
		"From: <sip:caller@example.test>;tag=caller\r\n" +
		"To: <sip:callee@example.test>\r\n" +
		"Call-ID: preparation@example.test\r\n" +
		"CSeq: 1 OPTIONS\r\n" +
		"Route: <" + preparationStrictTarget + ">;position=first, " + preparationLooseRoute + "\r\n" +
		"Content-Length: 0\r\n\r\n"
	msg, err := sip.Parse([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func preparationWire(t *testing.T, message *sip.Message) []byte {
	t.Helper()
	size, err := message.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	dst := make([]byte, size)
	n, err := message.WriteToBuffer(dst)
	if err != nil {
		t.Fatal(err)
	}
	return dst[:n]
}

func requirePreparedTarget(t *testing.T, message *sip.Message, want string) {
	t.Helper()
	target, err := message.RequestTargetText()
	if err != nil || string(target) != want {
		t.Fatalf("Request-URI = (%q, %v), want %q", target, err, want)
	}
}
