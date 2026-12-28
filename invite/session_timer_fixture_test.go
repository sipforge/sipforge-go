package invite_test

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const timerAllowUpdate = "Allow: INVITE, ACK, BYE, UPDATE\r\n"
const timerPeerTag = "timer-peer"

type timerClockTask struct {
	at  time.Time
	run func()
}

type timerTestClock struct {
	mu      sync.Mutex
	now     time.Time
	tasks   []*timerClockTask
	changed chan struct{}
}

func newTimerTestClock() *timerTestClock {
	return &timerTestClock{now: time.Now(), changed: make(chan struct{}, 1)}
}

func (c *timerTestClock) getNow() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *timerTestClock) after(_ *sipforge.Dialog, delay time.Duration, fn func()) (func(), error) {
	c.mu.Lock()
	task := &timerClockTask{at: c.now.Add(delay), run: fn}
	c.tasks = append(c.tasks, task)
	c.mu.Unlock()
	select {
	case c.changed <- struct{}{}:
	default:
	}
	return func() {
		c.mu.Lock()
		task.run = nil
		c.mu.Unlock()
	}, nil
}

func (c *timerTestClock) nextLocked() *timerClockTask {
	var next *timerClockTask
	for _, task := range c.tasks {
		if task.run != nil && (next == nil || task.at.Before(next.at)) {
			next = task
		}
	}
	return next
}

func (c *timerTestClock) next(t *testing.T) time.Time {
	t.Helper()
	timeout := time.NewTimer(sessionTestWait)
	defer timeout.Stop()
	for {
		c.mu.Lock()
		next := c.nextLocked()
		c.mu.Unlock()
		if next != nil {
			return next.at
		}
		select {
		case <-c.changed:
		case <-timeout.C:
			t.Fatal("no session timer task was armed")
		}
	}
}

func (c *timerTestClock) advanceTo(t *testing.T, at time.Time) {
	t.Helper()
	for range 32 {
		c.mu.Lock()
		if at.Before(c.now) {
			c.mu.Unlock()
			t.Fatal("attempt to move the session timer clock backward")
		}
		next := c.nextLocked()
		if next == nil || next.at.After(at) {
			c.now = at
			c.mu.Unlock()
			return
		}
		fn := next.run
		next.run = nil
		if next.at.After(c.now) {
			c.now = next.at
		}
		c.mu.Unlock()
		fn()
	}
	t.Fatal("too many session timer callbacks in one clock advance")
}

func (c *timerTestClock) advanceNext(t *testing.T) time.Time {
	t.Helper()
	at := c.next(t)
	c.advanceTo(t, at)
	return at
}

func (c *timerTestClock) assertIdle(t *testing.T) {
	t.Helper()
	c.mu.Lock()
	next := c.nextLocked()
	c.mu.Unlock()
	if next != nil {
		t.Fatalf("session timer unexpectedly armed for %v", next.at)
	}
}

type sessionTimerWireEvent struct {
	method string
	cseq   uint32
	status int
	kind   sipforge.TransactionEventKind
	at     time.Time
	err    error
}

type sessionTimerTestPeer struct {
	clock       *timerTestClock
	endpoint    *sipforge.Endpoint
	service     *invite.Service
	transport   *sipforge.Transport
	peer        *net.UDPConn
	session     *invite.Session
	states      chan invite.StateEvent
	media       chan invite.ExchangeResult
	events      chan sessionTimerWireEvent
	ackReady    chan struct{}
	initial     *sip.Message
	local       string
	remote      string
	contact     string
	peerContact string
}

func openSessionTimerPeer(t *testing.T, timers sipforge.TransactionTimers, options invite.SessionTimerOptions, role sipforge.TransactionRole, initialFields string, delegateACK bool, configure ...func(*invite.SessionOptions)) *sessionTimerTestPeer {
	t.Helper()
	e, service := sessionEndpoint(t, timers)
	for range 2 {
		if err := service.EnableSessionTimers(); err != nil {
			t.Fatal(err)
		}
	}
	clock := newTimerTestClock()
	invite.SetSessionTimerClockForTest(service, clock.getNow, clock.after)
	return openSessionTimerPeerOnService(t, e, service, clock, options, role, initialFields, delegateACK, configure...)
}

func openSessionTimerPeerOnService(t *testing.T, e *sipforge.Endpoint, service *invite.Service, clock *timerTestClock, options invite.SessionTimerOptions, role sipforge.TransactionRole, initialFields string, delegateACK bool, configure ...func(*invite.SessionOptions)) *sessionTimerTestPeer {
	t.Helper()
	transport, peer := sessionUDP(t, e)
	f := &sessionTimerTestPeer{
		clock: clock, endpoint: e, service: service, transport: transport, peer: peer,
		states: make(chan invite.StateEvent, 16), media: make(chan invite.ExchangeResult, 16),
		events: make(chan sessionTimerWireEvent, 64), ackReady: make(chan struct{}, 4),
	}
	opts := invite.SessionOptions{
		SessionTimer: options,
		OnState:      func(_ *invite.Session, ev invite.StateEvent) { f.states <- ev },
		OnExchange:   func(_ *invite.Session, ev invite.ExchangeResult) { f.media <- ev },
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, ev sipforge.TransactionEvent) {
			if ev.Kind != sipforge.TransactionReceive && ev.Kind != sipforge.TransactionTransmit && ev.Kind != sipforge.TransactionProtocolTimer {
				return
			}
			at := time.Now()
			if ev.Receive != nil {
				at = ev.Receive.ReceivedAt()
			}
			info := tx.Info()
			f.events <- sessionTimerWireEvent{method: string(info.Method.Token()), cseq: info.CSeq, status: ev.StatusCode, kind: ev.Kind, at: at, err: ev.Err}
		},
	}
	if delegateACK {
		opts.OnACK = func(*invite.Session) { f.ackReady <- struct{}{} }
	}
	for _, apply := range configure {
		apply(&opts)
	}
	if role == sipforge.TransactionClient {
		f.session, _, f.peerContact = sessionClient(t, e, service, transport, peer, opts)
		f.contact = "sip:caller@" + transport.LocalAddr().String()
		f.initial = sessionSendInvite(t, f.session, pionDescription(t, []byte(fullDescription)), transport, peer)
		f.local = sessionHeader(f.initial, "From")
		f.remote = sessionHeader(f.initial, "To") + ";tag=" + timerPeerTag
		sessionState(t, f.states, invite.Null, invite.Calling)
		return f
	}
	f.contact = "sip:callee@" + transport.LocalAddr().String()
	f.peerContact = "sip:caller@" + sessionPeerAddress(peer).String()
	results := sessionServerReceiver(t, e, service, transport.LocalAddr(), "", opts)
	request := sessionWireInvite(f.contact, f.peerContact, sessionPeerAddress(peer).String(), "UDP", initialFields+sdpField, []byte(fullDescription))
	f.initial = parseDescriptionMessage(t, request)
	f.remote = sessionHeader(f.initial, "From")
	f.send(t, request)
	f.session = sessionServer(t, results)
	return f
}

func (f *sessionTimerTestPeer) send(t *testing.T, wire []byte) {
	t.Helper()
	sessionUDPWrite(t, f.peer, f.transport.LocalAddr(), wire)
}

func (f *sessionTimerTestPeer) request(method string, seq int, branch, fields string) []byte {
	via := fmt.Sprintf("SIP/2.0/UDP %s;branch=z9hG4bK-%s;rport", sessionPeerAddress(f.peer), branch)
	if method == "UPDATE" || method == "INVITE" {
		fields += fmt.Sprintf("Contact: <%s>\r\n", f.peerContact)
	}
	return fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: %s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\n%sContent-Length: 0\r\n\r\n",
		method, f.contact, via, f.remote, f.local, sessionHeader(f.initial, "Call-ID"), seq, method, fields)
}

func (f *sessionTimerTestPeer) read(t *testing.T, method string) *sip.Message {
	t.Helper()
	deadline := time.Now().Add(sessionTestWait)
	for {
		wire, out := sessionUDPReadUntil(t, f.peer, deadline)
		actual := string(out.Method().Token())
		if actual == method {
			return out
		}
		if actual != "INVITE" || sessionHeader(out, "CSeq") != sessionHeader(f.initial, "CSeq") {
			t.Fatalf("wire request = %q, want %s", wire, method)
		}
	}
}

func (f *sessionTimerTestPeer) expectEvent(t *testing.T, method string, status int, kind sipforge.TransactionEventKind) sessionTimerWireEvent {
	t.Helper()
	return f.expectWireEvent(t, method, 0, status, kind)
}

func (f *sessionTimerTestPeer) expectRequestEvent(t *testing.T, request *sip.Message, status int, kind sipforge.TransactionEventKind) sessionTimerWireEvent {
	t.Helper()
	_, field, _ := request.FindHeaderByType(sip.HeaderCSeq, 0)
	number, method, valid := field.CSeq()
	if !valid {
		t.Fatal("wire request did not have a typed CSeq")
	}
	return f.expectWireEvent(t, string(method.Token()), number, status, kind)
}

func (f *sessionTimerTestPeer) expectWireEvent(t *testing.T, method string, cseq uint32, status int, kind sipforge.TransactionEventKind) sessionTimerWireEvent {
	t.Helper()
	timeout := time.NewTimer(sessionTestWait)
	defer timeout.Stop()
	for {
		select {
		case ev := <-f.events:
			if ev.method == method && ev.status == status && ev.kind == kind && (cseq == 0 || ev.cseq == cseq) {
				return ev
			}
		case <-timeout.C:
			t.Fatalf("missing transaction event method=%s CSeq=%d status=%d kind=%v", method, cseq, status, kind)
		}
	}
}

func (f *sessionTimerTestPeer) clientFinal(t *testing.T, request *sip.Message, fields string) {
	t.Helper()
	f.send(t, reliableResponse(request, 200, timerPeerTag, f.peerContact, fields, sessionAnswer))
}

func (f *sessionTimerTestPeer) acknowledgeClient(t *testing.T, invitation *sip.Message, manual bool) {
	t.Helper()
	if manual {
		sessionEvent(t, f.ackReady)
		draft, err := f.session.PrepareACK()
		if err != nil {
			t.Fatal(err)
		}
		if err := f.session.SendACK(t.Context(), draft); err != nil {
			draft.Release()
			t.Fatal(err)
		}
	}
	ack := f.read(t, "ACK")
	sessionACKIdentity(t, ack, invitation, timerPeerTag)
	sessionBody(t, ack, "")
	if reliableContains(ack, "Supported", "timer") || sessionHeader(ack, "Session-Expires") != "" || sessionHeader(ack, "Min-SE") != "" {
		t.Fatal("INVITE ACK carried timer negotiation fields")
	}
}

func (f *sessionTimerTestPeer) confirmClient(t *testing.T, fields string) {
	t.Helper()
	f.clientFinal(t, f.initial, fields)
	sessionState(t, f.states, invite.Calling, invite.Connecting)
	f.acknowledgeClient(t, f.initial, false)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, f.media)
}

func (f *sessionTimerTestPeer) prepareServerSuccess(t *testing.T) *sipforge.SendContext {
	t.Helper()
	success, err := f.session.PrepareResponse(200, "OK", pionDescription(t, []byte(sessionAnswer)))
	if err != nil {
		success.Release()
		t.Fatal(err)
	}
	return success
}

func (f *sessionTimerTestPeer) sendServerSuccess(t *testing.T, success *sipforge.SendContext) *sip.Message {
	t.Helper()
	result, pending, err := f.session.SendResponse(t.Context(), success)
	if err != nil {
		success.Release()
		t.Fatal(err)
	}
	if !pending && result.Err != nil {
		t.Fatal(result.Err)
	}
	wire, reply := sessionUDPRead(t, f.peer)
	if reply.StatusCode() != 200 || sessionHeader(reply, "CSeq") != sessionHeader(f.initial, "CSeq") {
		t.Fatalf("initial server success = %q", wire)
	}
	f.local = sessionHeader(reply, "To")
	return reply
}

func (f *sessionTimerTestPeer) ackServer(t *testing.T) {
	t.Helper()
	f.send(t, sessionWireACK(f.contact, sessionPeerAddress(f.peer).String(), "UDP", f.local, sessionRequestSequence, ""))
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, f.media)
}

func requireSessionTimerFields(t *testing.T, message *sip.Message, interval, minimum, refresher string) {
	t.Helper()
	value := sessionHeader(message, "Session-Expires")
	parts := strings.Split(value, ";")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) != interval || sessionHeader(message, "Min-SE") != minimum {
		t.Fatalf("Session-Expires = %q, Min-SE = %q, want interval %s minimum %q", value, sessionHeader(message, "Min-SE"), interval, minimum)
	}
	if refresher == "" {
		if len(parts) != 1 {
			t.Fatalf("Session-Expires %q did not leave refresher open", value)
		}
	} else if len(parts) != 2 || strings.TrimSpace(parts[1]) != "refresher="+refresher {
		t.Fatalf("Session-Expires %q did not select %s", value, refresher)
	}
}

func requireTimerAt(t *testing.T, actual, earliest, latest time.Time) {
	t.Helper()
	if actual.Before(earliest) || actual.After(latest) {
		t.Fatalf("timer is due at %v, want between %v and %v", actual, earliest, latest)
	}
}

func ninetySecondTimer(policy invite.SessionTimerPolicy) invite.SessionTimerOptions {
	return invite.SessionTimerOptions{Policy: policy, Minimum: 90 * time.Second, Interval: 90 * time.Second}
}
