package transfer_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transfer"
)

type referNotifierAdmission struct {
	notifier *transfer.Notifier
	dialog   *sipforge.Dialog
	tx       *sipforge.Transaction
	written  <-chan int
	err      error
}

type referServerFixture struct {
	peer       *referWirePeer
	route      event.NotifySendOptions
	admissions <-chan referNotifierAdmission
}

func newReferServer(t *testing.T, expires uint32, omitID bool) referServerFixture {
	t.Helper()
	p := newReferWirePeer(t)
	route := event.NotifySendOptions{Transport: p.transport, Peer: p.address()}
	admissions := make(chan referNotifierAdmission, 4)
	p.register(t, transfer.ServiceOptions{OnRefer: func(service *transfer.Service, ev transfer.ReferEvent) bool {
		written := make(chan int, 4)
		result := referNotifierAdmission{written: written}
		result.err = func() error {
			var err error
			result.tx, err = p.endpoint.NewServerTransaction(ev.Request, func(_ *sipforge.Transaction, change sipforge.TransactionEvent) {
				if change.Kind == sipforge.TransactionTransmit && change.StatusCode >= 200 {
					written <- change.StatusCode
				}
			})
			if err != nil {
				return err
			}
			if err := result.tx.FeedRequest(ev.Request); err != nil {
				return err
			}
			result.dialog, err = p.endpoint.NewServerReferDialog(ev.Request, result.tx, sipforge.ServerDialogOptions{
				ContactText: fmt.Appendf(nil, "<sip:sender@%s;gr=local-refer>", p.transport.LocalAddr()),
			})
			if err != nil {
				return err
			}
			result.notifier, err = service.NewNotifier(result.dialog, ev.Request, result.tx, transfer.NotifierOptions{
				Expires: expires, OmitEventID: omitID, NotifySend: route,
			})
			return err
		}()
		admissions <- result
		return true
	}})
	return referServerFixture{p, route, admissions}
}

func (f referServerFixture) admit(t *testing.T, id string) referNotifierAdmission {
	t.Helper()
	f.peer.inboundTransfer(t, "REFER", id, 49, "", "Refer-To: <sip:target-elsewhere@example.test>\r\n"+
		"Accept: message/sipfrag\r\nExpires: 600\r\n", "approved application data")
	a := awaitValue(t, f.admissions)
	if a.tx != nil {
		t.Cleanup(a.tx.Release)
	}
	if a.dialog != nil {
		t.Cleanup(a.dialog.Release)
	}
	if a.notifier != nil {
		t.Cleanup(a.notifier.Close)
	}
	if a.err != nil || a.notifier == nil {
		t.Fatalf("allocate refer notifier: %v", a.err)
	}
	return a
}

func (f referServerFixture) accept(t *testing.T, a referNotifierAdmission) *sip.Message {
	t.Helper()
	if err := a.notifier.RespondRefer(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	resp := f.peer.final(t, 200, "49 REFER")
	if got := awaitValue(t, a.written); got != 200 {
		t.Fatalf("initial REFER write=%d", got)
	}
	if contact := headerFields(resp, "Contact"); len(contact) != 1 || !strings.Contains(contact[0], ";gr=local-refer") {
		t.Fatalf("accepted REFER Contact = %q", contact)
	}
	if generated := headerFields(resp, "Expires"); len(generated) != 0 {
		t.Fatalf("accepted REFER generated an Expires field: %q", generated)
	}
	f.peer.expectQuiet(t)
	return resp
}

func requireSipfrag(t *testing.T, msg *sip.Message, content string) {
	t.Helper()
	body := msg.Body()
	if body == nil || string(body.Bytes()) != content {
		t.Fatalf("REFER report body = %v, want %q", body, content)
	}
	m := body.MediaType()
	if string(m.Type) != "message" || string(m.Subtype) != "sipfrag" {
		t.Fatalf("REFER report media = %+v", m)
	}
	if len(m.Parameters) > 0 && (len(m.Parameters) != 1 || string(m.Parameters[0].Name) != "version" || string(m.Parameters[0].Value) != "2.0") {
		t.Fatalf("unexpected SIP fragment parameters: %+v", m.Parameters)
	}
}

func requireReferInterval(t *testing.T, msg *sip.Message, max uint32) {
	t.Helper()
	_, row, _ := msg.FindHeaderByType(sip.HeaderSubscriptionState, 0)
	parsed, ok := row.SubscriptionState()
	if !ok || string(parsed.State) != "active" || !parsed.HasExpires || parsed.Expires == 0 || parsed.Expires > max {
		t.Fatalf("refer lease = %+v, want active with duration 1..%d", parsed, max)
	}
}

func (f referServerFixture) sendReport(t *testing.T, n *transfer.Notifier, code int, reason string) *sip.Message {
	t.Helper()
	draft, err := n.PrepareReport(code, reason)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.SendNotify(t.Context(), draft, f.route); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	return f.peer.request(t, "NOTIFY")
}

func (p *referWirePeer) ackNotify(t *testing.T, m *sip.Message) {
	t.Helper()
	p.reply(t, m, 200, headerValue(t, m, sip.HeaderTo), "")
}

func awaitNotifierState(t *testing.T, n *transfer.Notifier, state event.State) {
	t.Helper()
	deadline := time.NewTimer(peerWait)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for n.Info().State != state {
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("refer notifier state did not become %v: %+v", state, n.Info())
		}
	}
}

func TestREFERNotifierCurrentRefreshAndRemovalUseTheExactCSeq(t *testing.T) {
	f := newReferServer(t, 90, true)
	p := f.peer
	p.inboundTransfer(t, "SUBSCRIBE", "no-refer-yet", 11, "", "Event: refer\r\nExpires: 60\r\n", "")
	p.final(t, 403, "11 SUBSCRIBE")
	p.expectQuiet(t)

	a := f.admit(t, "current")
	n := a.notifier
	result := f.accept(t, a)
	if info := n.Info(); info.Expires != 90 || info.State != event.Null {
		t.Fatalf("REFER did not leave notifier-selected grant pending: %+v", info)
	}
	const trying = "SIP/2.0 100 Trying\r\n"
	first := f.sendReport(t, n, 100, "")
	requireSipfrag(t, first, trying)
	requireReferInterval(t, first, 90)
	if identity := headerValue(t, first, sip.HeaderEvent); identity != "refer" {
		t.Fatalf("first Event = %q, want refer without ID", identity)
	}
	p.ackNotify(t, first)
	awaitNotifierState(t, n, event.Active)
	current, err := n.PrepareCurrent()
	if err != nil {
		t.Fatal(err)
	}
	requireSipfrag(t, current.Message(), trying)
	requireReferInterval(t, current.Message(), 90)
	current.Release()
	p.expectQuiet(t)

	to := headerValue(t, result, sip.HeaderTo)
	p.inboundTransfer(t, "SUBSCRIBE", "current", 50, to, "Event: refer;id=50\r\nExpires: 45\r\n", "")
	p.final(t, 403, "50 SUBSCRIBE")
	p.expectQuiet(t)
	if n.Info().Expires != 90 || n.Info().State != event.Active {
		t.Fatal("wrong CSeq changed refer usage")
	}
	p.inboundTransfer(t, "SUBSCRIBE", "current", 51, to, "Event: refer;id=49\r\nExpires: 45\r\n", "")
	renewed := p.final(t, 200, "51 SUBSCRIBE")
	if value := headerValue(t, renewed, sip.HeaderExpires); value != "45" {
		t.Fatalf("renewal grant = %q", value)
	}
	confirm := p.request(t, "NOTIFY")
	requireSipfrag(t, confirm, trying)
	requireReferInterval(t, confirm, 45)
	p.ackNotify(t, confirm)

	p.inboundTransfer(t, "SUBSCRIBE", "current", 52, to, "Event: refer;id=49\r\nExpires: 0\r\n", "")
	ended := p.final(t, 200, "52 SUBSCRIBE")
	if value := headerValue(t, ended, sip.HeaderExpires); value != "0" {
		t.Fatalf("removal grant = %q", value)
	}
	final := p.request(t, "NOTIFY")
	if state := headerValue(t, final, sip.HeaderSubscriptionState); !strings.HasPrefix(state, "terminated;") || strings.Contains(state, "expires") {
		t.Fatalf("ended report subscription state = %q", state)
	}
	requireSipfrag(t, final, trying)
	p.ackNotify(t, final)
	awaitNotifierState(t, n, event.Terminated)
	p.expectQuiet(t)
}

func TestREFERNotifierFinalFirstAndCoalescedProgress(t *testing.T) {
	for _, test := range []struct {
		name     string
		code     int
		phrase   string
		progress bool
	}{
		{"failure first", 486, "Target Busy", false},
		{"success first", 200, "OK", false},
		{"terminal after fast provisional events", 486, "Target Busy", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newReferServer(t, 90, false)
			a := f.admit(t, "reports")
			f.accept(t, a)
			n := a.notifier
			if test.progress {
				first := f.sendReport(t, n, 100, "")
				requireSipfrag(t, first, "SIP/2.0 100 Trying\r\n")
				f.peer.ackNotify(t, first)
				awaitNotifierState(t, n, event.Active)
				for _, progress := range []int{180, 183} {
					draft, err := n.PrepareReport(progress, "")
					if err != nil {
						t.Fatal(err)
					}
					if err := n.SendNotify(t.Context(), draft, f.route); err != nil {
						draft.Release()
						t.Fatal(err)
					}
				}
				f.peer.expectQuiet(t)
			}
			final := f.sendReport(t, n, test.code, test.phrase)
			if state := headerValue(t, final, sip.HeaderSubscriptionState); state != "terminated;reason=noresource" {
				t.Fatalf("normal terminal reason = %q", state)
			}
			if got := headerValue(t, final, sip.HeaderEvent); got != "refer;id=49" {
				t.Fatalf("terminal report identity = %q", got)
			}
			requireSipfrag(t, final, "SIP/2.0 "+strconv.Itoa(test.code)+" "+test.phrase+"\r\n")
			f.peer.ackNotify(t, final)
			awaitNotifierState(t, n, event.Terminated)
		})
	}
}
