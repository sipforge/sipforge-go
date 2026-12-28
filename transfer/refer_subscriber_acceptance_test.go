package transfer_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transfer"
)

func newReferSubscriber(t *testing.T, service *transfer.Service, dialog *sipforge.Dialog, options transfer.SubscriberOptions) *transfer.Subscriber {
	t.Helper()
	subscriber, err := service.NewSubscriber(dialog, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(subscriber.Close)
	return subscriber
}

func (p *referWirePeer) sendRefer(t *testing.T, sub *transfer.Subscriber, draft *sipforge.SendContext) *sip.Message {
	t.Helper()
	if err := sub.SendRefer(t.Context(), draft, event.SubscribeSendOptions{Transport: p.transport, Peer: p.address()}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	return p.request(t, "REFER")
}

func prepareRefer(t *testing.T, sub *transfer.Subscriber, target string, options transfer.ReferOptions) *sipforge.SendContext {
	t.Helper()
	draft, err := sub.PrepareRefer(referURI(t, target), options)
	if err != nil {
		t.Fatal(err)
	}
	return draft
}

func requireReferEnvelope(t *testing.T, m *sip.Message, target, referTo string) {
	t.Helper()
	if !m.IsRequest() || string(m.Method().Token()) != "REFER" || referTarget(t, m) != target {
		t.Fatalf("REFER recipient = %q, want %q; method %q", referTarget(t, m), target, m.Method().Token())
	}
	if got := headerFields(m, "Refer-To"); !slices.Equal(got, []string{referTo}) {
		t.Fatalf("Refer-To = %q, want %q", got, referTo)
	}
	if got := headerFields(m, "Contact"); len(got) != 1 {
		t.Fatalf("REFER Contact = %q", got)
	}
	if accept := headerValue(t, m, sip.HeaderAccept); accept != "message/sipfrag" && accept != "message/sipfrag;version=2.0" {
		t.Fatalf("REFER Accept = %q", accept)
	}
}

func TestREFERPreparationChoosesRecipientAndDialogIndependently(t *testing.T) {
	for _, gruu := range []bool{false, true} {
		t.Run(fmt.Sprintf("peer GRUU=%t", gruu), func(t *testing.T) {
			p := newReferWirePeer(t)
			events, service := p.register(t, transfer.ServiceOptions{})
			if !p.endpoint.HasCapability(sip.HeaderAllow, []byte("REFER")) {
				t.Fatal("transfer registration failed to advertise REFER")
			}
			pkg, known := events.Package("ReFeR")
			if !known || !pkg.Notifier || !pkg.AllowForks || !slices.Equal(pkg.MediaTypes, []string{"message/sipfrag"}) {
				t.Fatalf("refer package registration = %+v, %t", pkg, known)
			}
			old := p.confirmedDialog(t, gruu)
			before := old.Info()
			options := transfer.SubscriberOptions{LegacyDialogReuse: true}
			wantTarget := fmt.Sprintf("sip:established@%s", p.address())
			if gruu {
				wantTarget = fmt.Sprintf("sip:alternate-recipient@%s;gr=explicit-recipient", p.address())
				options.Recipient = referURI(t, wantTarget)
			}
			sub := newReferSubscriber(t, service, old, options)
			const attended = "sip:referred@example.test?Replaces=target%3Bto-tag%3Dr%3Bfrom-tag%3Dl"
			const applicationData = "application approval still pending\x00"
			referSub := referHeader(t, "Refer-Sub", "false")
			body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, []byte(applicationData))
			if err != nil {
				t.Fatal(err)
			}
			draft := prepareRefer(t, sub, attended, transfer.ReferOptions{Headers: []sip.Header{referSub}, Body: body})
			requireReferEnvelope(t, draft.Message(), wantTarget, "<"+attended+">")
			if got := headerFields(draft.Message(), "Refer-Sub"); !slices.Equal(got, []string{"false"}) {
				t.Fatalf("generic Refer-Sub proposal = %q", got)
			}
			p.expectQuiet(t)
			if sub.Info().State != event.Null || old.Info().NextLocalCSeq != before.NextLocalCSeq {
				t.Fatal("preparation changed the original call or subscription state")
			}
			wire := p.sendRefer(t, sub, draft)
			requireReferEnvelope(t, wire, wantTarget, "<"+attended+">")
			if content := wire.Body(); content == nil || string(content.Bytes()) != applicationData ||
				headerValue(t, wire, sip.HeaderContentType) != "application/octet-stream" {
				t.Fatalf("wire REFER did not retain the application's opaque body: %v", content)
			}
			switch {
			case gruu:
				if referTag(t, wire, sip.HeaderTo) != "" || headerValue(t, wire, sip.HeaderCallID) == before.Key.CallID {
					t.Fatal("GRUU REFER did not use a distinct untagged dialog")
				}
				td := headerFields(wire, "Target-Dialog")
				if len(td) != 1 || !strings.HasPrefix(td[0], before.Key.CallID+";") ||
					!strings.Contains(td[0], "local-tag="+before.Key.RemoteTag) ||
					!strings.Contains(td[0], "remote-tag="+before.Key.LocalTag) {
					t.Fatalf("recipient-oriented Target-Dialog = %q, original %+v", td, before.Key)
				}
				if old.Info().NextLocalCSeq != before.NextLocalCSeq {
					t.Fatal("fresh REFER advanced the original dialog CSeq")
				}
			case !gruu:
				if referTag(t, wire, sip.HeaderTo) != before.Key.RemoteTag || headerValue(t, wire, sip.HeaderCallID) != before.Key.CallID ||
					referTag(t, wire, sip.HeaderFrom) != before.Key.LocalTag || referCSeq(t, wire) != before.NextLocalCSeq ||
					!slices.Equal(headerFields(wire, "Route"), []string{fmt.Sprintf("<sip:%s;lr>", p.address())}) {
					t.Fatal("legacy REFER did not preserve the call identity, route and sequence")
				}
			}
			to := headerValue(t, wire, sip.HeaderTo)
			tag := before.Key.RemoteTag
			if gruu {
				tag = "fresh-refer-dialog"
				to += ";tag=" + tag
			}
			p.reply(t, wire, 200, to, fmt.Sprintf("Contact: <sip:recipient@%s;gr=receiver>\r\n", p.address()))
			p.notifyRefer(t, wire, 1, tag, "refer", "active;expires=90", "message/sipfrag", "SIP/2.0 100 Trying\r\n")
			p.final(t, 200, "1 NOTIFY")
			if old.Info().State != sipforge.DialogConfirmed || old.Info().Key != before.Key {
				t.Fatal("REFER changed the established INVITE dialog")
			}
			p.expectQuiet(t)
		})
	}
}

func (p *referWirePeer) notifyRefer(t *testing.T, initial *sip.Message, seq uint32, tag, identity, state, media, content string) {
	t.Helper()
	from := headerValue(t, initial, sip.HeaderTo)
	contact := fmt.Sprintf("sip:recipient@%s;gr=refer-notifier", p.address())
	if referTag(t, initial, sip.HeaderTo) == "" {
		from += ";tag=" + tag
	} else {
		contact = fmt.Sprintf("sip:established@%s", p.address())
	}
	fields := ""
	if media != "" {
		fields = "Content-Type: " + media + "\r\n"
	}
	p.write(t, fmt.Appendf(nil, "NOTIFY sip:sender@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-refer-%s-%d-%d;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d NOTIFY\r\n"+
		"Contact: <%s>\r\nEvent: %s\r\nSubscription-State: %s\r\n%sContent-Length: %d\r\n\r\n%s",
		p.transport.LocalAddr(), p.address(), tag, referCSeq(t, initial), seq, from, headerValue(t, initial, sip.HeaderFrom),
		headerValue(t, initial, sip.HeaderCallID), seq, contact, identity, state, fields, len(content), content))
}

type subscriberReferReport struct {
	key     sipforge.DialogKey
	status  transfer.StatusFragment
	request *sip.Message
	err     error
}

func referObserveNotify(out chan<- subscriberReferReport) func(*transfer.Subscriber, transfer.NotifyEvent) event.NotifyResponse {
	return func(_ *transfer.Subscriber, in transfer.NotifyEvent) event.NotifyResponse {
		request, err := in.Request.Clone()
		out <- subscriberReferReport{in.Dialog, in.Status, request, err}
		return event.NotifyResponse{}
	}
}

func requireReferReport(t *testing.T, report subscriberReferReport, tag string, code int, reason, raw string) {
	t.Helper()
	if report.err != nil || report.request == nil || report.key.RemoteTag != tag ||
		report.status.StatusCode != code || report.status.Reason != reason || string(report.status.Bytes) != raw {
		t.Fatalf("refer report = %+v, want %s %d %q %q", report, tag, code, reason, raw)
	}
	body := report.request.Body()
	if body == nil || string(body.Bytes()) != raw {
		t.Fatalf("incoming SIP entity does not expose its original bytes: %v", body)
	}
	media := body.MediaType()
	if string(media.Type) != "message" || string(media.Subtype) != "sipfrag" {
		t.Fatalf("incoming report media = %+v", media)
	}
}

func TestREFERSubscriberReceivesEarlyAndForkedSIPFragments(t *testing.T) {
	p := newReferWirePeer(t)
	_, service := p.register(t, transfer.ServiceOptions{})
	states := make(chan event.StateEvent, 12)
	notifies := make(chan subscriberReferReport, 8)
	transactions := make(chan int, 4)
	sub := newReferSubscriber(t, service, p.dialog(t), transfer.SubscriberOptions{
		OnState:  func(_ *transfer.Subscriber, ev event.StateEvent) { states <- ev },
		OnNotify: referObserveNotify(notifies),
		OnTransaction: func(_ *transfer.Subscriber, tx *sipforge.Transaction, ev sipforge.TransactionEvent) {
			if tx != nil && ev.Kind == sipforge.TransactionReceive && ev.StatusCode >= 200 && string(tx.Info().Method.Token()) == "REFER" {
				transactions <- ev.StatusCode
			}
		},
	})
	draft := prepareRefer(t, sub, "sip:referred@example.test", transfer.ReferOptions{})
	if got := headerFields(draft.Message(), "Expires"); len(got) != 0 {
		t.Fatalf("implicit REFER added Expires: %q", got)
	}
	wire := p.sendRefer(t, sub, draft)
	id := "refer;id=" + strconv.FormatUint(uint64(referCSeq(t, wire)), 10)
	const trying = "SIP/2.0 100 Trying\r\n"
	p.notifyRefer(t, wire, 1, "A", "refer", "active;expires=90", "message/sipfrag", trying)
	reportA := awaitValue(t, notifies)
	requireReferReport(t, reportA, "A", 100, "Trying", trying)
	p.final(t, 200, "1 NOTIFY")
	activeA := awaitReferState(t, states, event.Active)
	if got, known := sub.InfoFor(activeA.Dialog); !known || got.Expires != 90 || got.Deadline.IsZero() {
		t.Fatalf("NOTIFY did not establish its own duration: %+v, %t", got, known)
	}
	if status, known := sub.StatusFor(activeA.Dialog); !known || status.StatusCode != 100 || string(status.Bytes) != trying {
		t.Fatalf("accepted first report not committed: %+v, %t", status, known)
	}
	p.reply(t, wire, 202, headerValue(t, wire, sip.HeaderTo)+";tag=A", fmt.Sprintf("Contact: <sip:recipient@%s;gr=refer-notifier>\r\n", p.address()))
	if got := awaitValue(t, transactions); got != 202 {
		t.Fatalf("received final REFER transaction status = %d, want 202", got)
	}
	const progress = "SIP/2.0 183 Session Progress\r\n"
	p.notifyRefer(t, wire, 1, "B", id, "active;expires=55", "message/sipfrag;version=2.0", progress)
	reportB := awaitValue(t, notifies)
	requireReferReport(t, reportB, "B", 183, "Session Progress", progress)
	p.final(t, 200, "1 NOTIFY")
	activeB := awaitReferState(t, states, event.Active)
	if activeA.Dialog.RemoteTag != "A" || activeB.Dialog.RemoteTag != "B" || len(sub.Branches()) != 2 {
		t.Fatalf("independent branches = %+v", sub.Branches())
	}

	const accepted = "SIP/2.0 200 OK\r\n"
	p.notifyRefer(t, wire, 2, "A", id, "terminated;reason=noresource", "message/sipfrag", accepted)
	requireReferReport(t, awaitValue(t, notifies), "A", 200, "OK", accepted)
	p.final(t, 200, "2 NOTIFY")
	endedA := awaitReferState(t, states, event.Terminated)
	if status, known := sub.StatusFor(endedA.Dialog); !known || status.StatusCode != 200 || len(sub.Branches()) != 1 || sub.Branches()[0].Dialog != activeB.Dialog {
		t.Fatalf("terminal report on A changed branch B: status=%+v known=%t live=%+v", status, known, sub.Branches())
	}
	const busy = "SIP/2.0 486 Target Busy\r\nRetry-After: 6\r\n"
	p.notifyRefer(t, wire, 2, "B", id, "terminated;reason=noresource", "message/sipfrag", busy)
	requireReferReport(t, awaitValue(t, notifies), "B", 486, "Target Busy", busy)
	p.final(t, 200, "2 NOTIFY")
	endedB := awaitReferState(t, states, event.Terminated)
	if status, known := sub.StatusFor(endedB.Dialog); !known || status.StatusCode != 486 || string(status.Bytes) != busy || len(sub.Branches()) != 0 {
		t.Fatalf("terminal report on B = %+v, known %t, branches %+v", status, known, sub.Branches())
	}
}

func TestREFERAcceptanceAndFailureDoNotImplyAction(t *testing.T) {
	for _, code := range []int{200, 202, 403} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			p := newReferWirePeer(t)
			_, service := p.register(t, transfer.ServiceOptions{})
			states := make(chan event.StateEvent, 8)
			finals := make(chan int, 4)
			notifies := make(chan subscriberReferReport, 4)
			sub := newReferSubscriber(t, service, p.dialog(t), transfer.SubscriberOptions{
				OnState:  func(_ *transfer.Subscriber, ev event.StateEvent) { states <- ev },
				OnNotify: referObserveNotify(notifies),
				OnTransaction: func(_ *transfer.Subscriber, tx *sipforge.Transaction, ev sipforge.TransactionEvent) {
					if tx != nil && ev.Kind == sipforge.TransactionReceive && ev.StatusCode >= 200 && string(tx.Info().Method.Token()) == "REFER" {
						finals <- ev.StatusCode
					}
				},
			})
			wire := p.sendRefer(t, sub, prepareRefer(t, sub, "sip:destination@example.test", transfer.ReferOptions{}))
			wanted := event.Accepted
			if code == 403 {
				wanted = event.Terminated
			}
			p.reply(t, wire, code, headerValue(t, wire, sip.HeaderTo)+";tag=final", fmt.Sprintf("Contact: <sip:recipient@%s;gr=refer-notifier>\r\n", p.address()))
			changed := awaitReferState(t, states, wanted)
			if got := awaitValue(t, finals); got != code {
				t.Fatalf("actual REFER final=%d, want %d", got, code)
			}
			if status, known := sub.StatusFor(changed.Dialog); known || status.StatusCode != 0 {
				t.Fatalf("REFER final inferred a report: %+v, %t", status, known)
			}
			p.expectQuiet(t)
			select {
			case report := <-notifies:
				t.Fatalf("unexpected report of unperformed action: %+v", report)
			default:
			}
		})
	}
}

func TestREFERLaterLegacyUsageRequiresItsExactCSeq(t *testing.T) {
	p := newReferWirePeer(t)
	_, service := p.register(t, transfer.ServiceOptions{})
	d := p.confirmedDialog(t, false)
	states := make(chan event.StateEvent, 14)
	notifies := make(chan subscriberReferReport, 8)
	options := transfer.SubscriberOptions{LegacyDialogReuse: true,
		OnState: func(_ *transfer.Subscriber, ev event.StateEvent) { states <- ev }, OnNotify: referObserveNotify(notifies)}
	first := newReferSubscriber(t, service, d, options)
	firstWire := p.sendRefer(t, first, prepareRefer(t, first, "sip:one@example.test", transfer.ReferOptions{}))
	const terminal = "SIP/2.0 200 OK\r\n"
	p.reply(t, firstWire, 200, headerValue(t, firstWire, sip.HeaderTo), fmt.Sprintf("Contact: <sip:established@%s>\r\n", p.address()))
	p.notifyRefer(t, firstWire, 1, "old-dialog", "refer", "terminated;reason=noresource", "message/sipfrag", terminal)
	requireReferReport(t, awaitValue(t, notifies), "old-dialog", 200, "OK", terminal)
	p.final(t, 200, "1 NOTIFY")
	awaitReferState(t, states, event.Terminated)
	first.Close()

	second := newReferSubscriber(t, service, d, options)
	secondWire := p.sendRefer(t, second, prepareRefer(t, second, "sip:two@example.test", transfer.ReferOptions{}))
	if referCSeq(t, secondWire) <= referCSeq(t, firstWire) || headerValue(t, secondWire, sip.HeaderCallID) != headerValue(t, firstWire, sip.HeaderCallID) {
		t.Fatal("second REFER did not use a fresh CSeq on the same legacy dialog")
	}
	p.reply(t, secondWire, 200, headerValue(t, secondWire, sip.HeaderTo), fmt.Sprintf("Contact: <sip:established@%s>\r\n", p.address()))
	p.notifyRefer(t, secondWire, 2, "old-dialog", "refer", "terminated;reason=noresource", "message/sipfrag", terminal)
	p.final(t, 481, "2 NOTIFY")
	id := fmt.Sprintf("refer;id=%d", referCSeq(t, secondWire))
	p.notifyRefer(t, secondWire, 3, "old-dialog", id, "terminated;reason=noresource", "message/sipfrag", terminal)
	requireReferReport(t, awaitValue(t, notifies), "old-dialog", 200, "OK", terminal)
	p.final(t, 200, "3 NOTIFY")
	awaitReferState(t, states, event.Terminated)
	if d.Info().State != sipforge.DialogConfirmed {
		t.Fatal("end of REFER reports terminated the old INVITE dialog")
	}
}

func TestREFERSubscriberSendsRefreshAndRemovalWithInitialCSeq(t *testing.T) {
	p := newReferWirePeer(t)
	_, service := p.register(t, transfer.ServiceOptions{})
	states := make(chan event.StateEvent, 10)
	reports := make(chan subscriberReferReport, 6)
	sub := newReferSubscriber(t, service, p.dialog(t), transfer.SubscriberOptions{
		OnState:  func(_ *transfer.Subscriber, ev event.StateEvent) { states <- ev },
		OnNotify: referObserveNotify(reports),
	})
	draft := prepareRefer(t, sub, "sip:referred@example.test", transfer.ReferOptions{
		Headers: []sip.Header{referHeader(t, "Refer-Sub", "false")},
	})
	wire := p.sendRefer(t, sub, draft)
	callID := headerValue(t, wire, sip.HeaderCallID)
	identity := fmt.Sprintf("refer;id=%d", referCSeq(t, wire))
	p.reply(t, wire, 200, headerValue(t, wire, sip.HeaderTo)+";tag=reports", fmt.Sprintf("Contact: <sip:recipient@%s;gr=refer-notifier>\r\n", p.address()))
	const trying = "SIP/2.0 100 Trying\r\n"
	p.notifyRefer(t, wire, 1, "reports", "refer", "active;expires=90", "message/sipfrag", trying)
	requireReferReport(t, awaitValue(t, reports), "reports", 100, "Trying", trying)
	p.final(t, 200, "1 NOTIFY")
	active := awaitReferState(t, states, event.Active)

	for i, expires := range []uint32{30, 0} {
		out, err := sub.PrepareSubscribe(event.SubscribeOptions{Dialog: active.Dialog, HasExpires: true, Expires: expires})
		if err != nil {
			t.Fatal(err)
		}
		if err := sub.SendSubscribe(t.Context(), out, event.SubscribeSendOptions{Transport: p.transport, Peer: p.address()}); err != nil {
			out.Release()
			t.Fatal(err)
		}
		refresh := p.request(t, "SUBSCRIBE")
		x := strconv.FormatUint(uint64(expires), 10)
		if headerValue(t, refresh, sip.HeaderEvent) != identity || headerValue(t, refresh, sip.HeaderExpires) != x ||
			headerValue(t, refresh, sip.HeaderCallID) != callID || referTag(t, refresh, sip.HeaderTo) != "reports" {
			t.Fatalf("wire SUBSCRIBE did not preserve the refer identity %q and requested interval %q", identity, x)
		}
		if refresh.Body() != nil {
			t.Fatal("refer SUBSCRIBE contained a body")
		}
		p.reply(t, refresh, 200, headerValue(t, refresh, sip.HeaderTo), "Expires: "+x+"\r\n")
		state := "active;expires=30"
		if expires == 0 {
			state = "terminated;reason=timeout"
		}
		p.notifyRefer(t, wire, uint32(i+2), "reports", identity, state, "message/sipfrag", trying)
		requireReferReport(t, awaitValue(t, reports), "reports", 100, "Trying", trying)
		p.final(t, 200, fmt.Sprintf("%d NOTIFY", i+2))
		if expires == 0 {
			awaitReferState(t, states, event.Terminated)
		} else {
			awaitReferState(t, states, event.Active)
		}
	}
	p.expectQuiet(t)
}

func TestREFERSubscriberRejectsInvalidReportsWithoutReplacingStatus(t *testing.T) {
	p := newReferWirePeer(t)
	_, service := p.register(t, transfer.ServiceOptions{})
	states := make(chan event.StateEvent, 10)
	reports := make(chan subscriberReferReport, 6)
	observe := referObserveNotify(reports)
	sub := newReferSubscriber(t, service, p.dialog(t), transfer.SubscriberOptions{
		OnState: func(_ *transfer.Subscriber, ev event.StateEvent) { states <- ev },
		OnNotify: func(s *transfer.Subscriber, ev transfer.NotifyEvent) event.NotifyResponse {
			observe(s, ev)
			if ev.Status.StatusCode == 180 {
				return event.NotifyResponse{StatusCode: 406}
			}
			return event.NotifyResponse{}
		},
	})
	wire := p.sendRefer(t, sub, prepareRefer(t, sub, "sip:referred@example.test", transfer.ReferOptions{}))
	p.reply(t, wire, 200, headerValue(t, wire, sip.HeaderTo)+";tag=A", fmt.Sprintf("Contact: <sip:recipient@%s;gr=refer-notifier>\r\n", p.address()))
	const trying = "SIP/2.0 100 Trying\r\n"
	const ringing = "SIP/2.0 180 Ringing\r\n"
	p.notifyRefer(t, wire, 1, "A", "refer", "active;expires=90", "message/sipfrag", trying)
	requireReferReport(t, awaitValue(t, reports), "A", 100, "Trying", trying)
	p.final(t, 200, "1 NOTIFY")
	active := awaitReferState(t, states, event.Active)

	p.notifyRefer(t, wire, 2, "A", "refer", "active;expires=90", "message/sipfrag;version=3.0", ringing)
	rejected := p.final(t, 415, "2 NOTIFY")
	if got := headerValue(t, rejected, sip.HeaderAccept); got != "message/sipfrag" {
		t.Fatalf("unsupported report media Accept = %q", got)
	}
	p.notifyRefer(t, wire, 3, "A", "refer", "active;expires=90", "message/sipfrag", strings.TrimSuffix(ringing, "\r\n"))
	p.final(t, 400, "3 NOTIFY")
	p.notifyRefer(t, wire, 4, "A", "refer", "active;expires=90", "message/sipfrag", ringing)
	requireReferReport(t, awaitValue(t, reports), "A", 180, "Ringing", ringing)
	p.final(t, 406, "4 NOTIFY")
	select {
	case unexpected := <-reports:
		t.Fatalf("invalid reports reached the application: %+v", unexpected)
	default:
	}
	if status, ok := sub.StatusFor(active.Dialog); !ok || status.StatusCode != 100 || string(status.Bytes) != trying {
		t.Fatalf("rejected reports replaced the accepted snapshot: %+v, %t", status, ok)
	}
}
