package dialogevent_test

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/dialogevent"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

const peerWait = 3 * time.Second

type dialogWirePeer struct {
	endpoint  *sipforge.Endpoint
	transport *sipforge.Transport
	conn      *net.UDPConn
}

func newDialogWirePeer(t *testing.T) *dialogWirePeer {
	t.Helper()
	p := &dialogWirePeer{}
	var err error
	p.endpoint, err = sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true,
		TransactionTimers:  sipforge.TransactionTimers{T1: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	p.transport, err = p.endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.transport.Release)
	p.conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.conn.Close() })
	return p
}

func (p *dialogWirePeer) address() netip.AddrPort {
	return p.conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func (p *dialogWirePeer) service(t *testing.T, events event.ServiceOptions, options dialogevent.PackageOptions) *event.Service {
	t.Helper()
	service, err := event.NewService(p.endpoint, events)
	if err != nil {
		t.Fatal(err)
	}
	if err := dialogevent.Register(service, options); err != nil {
		t.Fatal(err)
	}
	return service
}

func (p *dialogWirePeer) write(t *testing.T, wire []byte) {
	t.Helper()
	if n, err := p.conn.WriteToUDPAddrPort(wire, p.transport.LocalAddr()); err != nil || n != len(wire) {
		t.Fatalf("loopback write %d of %d: %v", n, len(wire), err)
	}
}

func (p *dialogWirePeer) read(t *testing.T) *sip.Message {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(peerWait)); err != nil {
		t.Fatal(err)
	}
	packet := make([]byte, 8192)
	n, source, err := p.conn.ReadFromUDPAddrPort(packet)
	if err != nil || source != p.transport.LocalAddr() {
		t.Fatalf("loopback read from %s: %v", source, err)
	}
	message, err := sip.Parse(packet[:n])
	if err != nil {
		t.Fatalf("parse packet: %v\n%s", err, packet[:n])
	}
	return message
}

func (p *dialogWirePeer) expectQuiet(t *testing.T) {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(35 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	packet := make([]byte, 8192)
	n, _, err := p.conn.ReadFromUDPAddrPort(packet)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unexpected SIP packet or read error: %v\n%s", err, packet[:n])
	}
}

func headerValue(t *testing.T, msg *sip.Message, kind sip.HeaderType) string {
	t.Helper()
	_, row, found := msg.FindHeaderByType(kind, 0)
	if !found {
		t.Fatalf("missing SIP header of type %v", kind)
	}
	return string(row.Value())
}

func (p *dialogWirePeer) final(t *testing.T, status int, cseq string) *sip.Message {
	t.Helper()
	for range 8 {
		msg := p.read(t)
		if !msg.IsRequest() && msg.StatusCode() < 200 {
			continue
		}
		if msg.IsRequest() || msg.StatusCode() != status || headerValue(t, msg, sip.HeaderCSeq) != cseq {
			t.Fatalf("want %d response to %s, got method %q status %d and CSeq %q",
				status, cseq, msg.Method().Token(), msg.StatusCode(), headerValue(t, msg, sip.HeaderCSeq))
		}
		return msg
	}
	t.Fatal("no final response")
	return nil
}

func (p *dialogWirePeer) reply(t *testing.T, msg *sip.Message, to, fields string) {
	t.Helper()
	p.write(t, fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
		headerValue(t, msg, sip.HeaderVia), headerValue(t, msg, sip.HeaderFrom), to,
		headerValue(t, msg, sip.HeaderCallID), headerValue(t, msg, sip.HeaderCSeq), fields))
}

func awaitValue[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(peerWait):
		t.Fatal("SIP callback did not run")
		var zero T
		return zero
	}
}

func newDialogSubscriber(t *testing.T, p *dialogWirePeer, service *event.Service, options dialogevent.SubscriberOptions) *dialogevent.Subscriber {
	t.Helper()
	local := fmt.Sprintf("<sip:subscriber@%s>", p.transport.LocalAddr())
	remote := fmt.Sprintf("<sip:monitor@%s>", p.address())
	dialog, err := p.endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte(local), RemoteText: []byte(remote), ContactText: []byte(local),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	subscriber, err := dialogevent.NewSubscriber(service, dialog, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(subscriber.Close)
	return subscriber
}

func requireSubscribe(t *testing.T, message *sip.Message, expectedIdentity, expectedCustom string, expectedExpires uint32) {
	t.Helper()
	if !message.IsRequest() || string(message.Method().Token()) != "SUBSCRIBE" {
		t.Fatalf("expected SUBSCRIBE, got %q %d", message.Method().Token(), message.StatusCode())
	}
	if got := headerValue(t, message, sip.HeaderEvent); got != expectedIdentity {
		t.Fatalf("Event = %q, want %q", got, expectedIdentity)
	}
	if got := headerValue(t, message, sip.HeaderExpires); got != strconv.FormatUint(uint64(expectedExpires), 10) {
		t.Fatalf("Expires = %q, want %d", got, expectedExpires)
	}
	if got := headerValue(t, message, sip.HeaderAccept); got != dialogInfoMedia {
		t.Fatalf("Accept = %q, want %q", got, dialogInfoMedia)
	}
	if body := message.Body(); body != nil && len(body.Bytes()) != 0 {
		t.Fatalf("SUBSCRIBE contains body %q", body.Bytes())
	}
	if _, _, found := message.FindHeaderByType(sip.HeaderContentType, 0); found {
		t.Fatal("bodyless SUBSCRIBE has a Content-Type header")
	}
	var actualCustom string
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if strings.EqualFold(string(row.WireName()), "X-Dialog-Fixture") {
			actualCustom = string(row.Value())
		}
	}
	if actualCustom != expectedCustom {
		t.Fatalf("custom header = %q, want %q", actualCustom, expectedCustom)
	}
}

func TestDialogPackageRegistrationAndUnsentPreparation(t *testing.T) {
	for _, test := range []struct {
		name          string
		compatibility bool
		duration      uint32
	}{
		{"RFC default", false, 3600},
		{"compatibility default", true, 600},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := newDialogWirePeer(t)
			service := p.service(t, event.ServiceOptions{}, dialogevent.PackageOptions{CompatibilityExpiry: test.compatibility})
			pkg, ok := service.Package("DiAlOg")
			if !ok || pkg.Name != "dialog" || !pkg.AllowForks || !pkg.Notifier ||
				pkg.DefaultExpires != test.duration || !slices.Equal(pkg.MediaTypes, []string{dialogInfoMedia}) ||
				!slices.Equal(service.AllowEvents(), []string{"dialog"}) {
				t.Fatalf("registration = %+v, Allow-Events = %q", pkg, service.AllowEvents())
			}
			header, err := sip.NewGenericHeader([]byte("X-Dialog-Fixture"), []byte("watcher-policy"))
			if err != nil {
				t.Fatal(err)
			}
			headers := []sip.Header{header}
			sub := newDialogSubscriber(t, p, service, dialogevent.SubscriberOptions{OmitEventID: true, Headers: headers})
			clear(headers)
			if sub.Info().State != event.Null || sub.Status().Position != nil || len(sub.Branches()) != 0 {
				t.Fatalf("new usage = %+v, status %+v", sub.Info(), sub.Status())
			}
			for _, operation := range []struct {
				options event.SubscribeOptions
				expiry  uint32
			}{
				{event.SubscribeOptions{}, test.duration},
				{event.SubscribeOptions{HasExpires: true, Expires: 60}, 60},
				{event.SubscribeOptions{HasExpires: true}, 0},
			} {
				draft, err := sub.PrepareSubscribe(operation.options)
				if err != nil {
					t.Fatal(err)
				}
				requireSubscribe(t, draft.Message(), "dialog", "watcher-policy", operation.expiry)
				draft.Release()
			}
			p.expectQuiet(t)
			if sub.Info().State != event.Null {
				t.Fatalf("unsent drafts changed usage to %v", sub.Info().State)
			}
		})
	}
}

type clientFixture struct {
	peer       *dialogWirePeer
	subscriber *dialogevent.Subscriber
	initial    *sip.Message
}

func startDialogClient(t *testing.T, options dialogevent.SubscriberOptions) clientFixture {
	t.Helper()
	p := newDialogWirePeer(t)
	service := p.service(t, event.ServiceOptions{}, dialogevent.PackageOptions{})
	subscriber := newDialogSubscriber(t, p, service, options)
	f := clientFixture{peer: p, subscriber: subscriber}
	f.initial = f.send(t, event.SubscribeOptions{HasExpires: true, Expires: 60})
	p.reply(t, f.initial, headerValue(t, f.initial, sip.HeaderTo)+";tag=A",
		fmt.Sprintf("Expires: 60\r\nContact: <sip:monitor@%s>\r\n", p.address()))
	return f
}

func (f clientFixture) send(t *testing.T, options event.SubscribeOptions) *sip.Message {
	t.Helper()
	draft, err := f.subscriber.PrepareSubscribe(options)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.subscriber.SendSubscribe(t.Context(), draft, event.SubscribeSendOptions{Transport: f.peer.transport, Peer: f.peer.address()}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	return f.peer.read(t)
}

func (f clientFixture) notify(t *testing.T, seq int, remoteTag, identity, state, media, body string) {
	t.Helper()
	p := f.peer
	fields := ""
	if media != "" {
		fields = "Content-Type: " + media + "\r\n"
	}
	p.write(t, fmt.Appendf(nil, "NOTIFY sip:subscriber@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-dialog-%s-%d;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: %s;tag=%s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d NOTIFY\r\n"+
		"Contact: <sip:monitor@%s>\r\nEvent: %s\r\nSubscription-State: %s\r\n%sContent-Length: %d\r\n\r\n%s",
		p.transport.LocalAddr(), p.address(), remoteTag, seq, headerValue(t, f.initial, sip.HeaderTo), remoteTag,
		headerValue(t, f.initial, sip.HeaderFrom), headerValue(t, f.initial, sip.HeaderCallID), seq,
		p.address(), identity, state, fields, len(body), body))
}

type dialogObservation struct {
	state    event.State
	key      sipforge.DialogKey
	position *dialogevent.Position
	document *dialogevent.Document
}

func requireObservation(t *testing.T, got dialogObservation, state event.State, id, entity string, version uint32) {
	t.Helper()
	if got.state != state || got.position == nil || got.position.State != "full" || got.position.Dialog.ID != id ||
		got.position.Entity != entity || (got.position.Element != nil) != (id != "") ||
		got.document == nil || got.document.Version() != version {
		t.Fatalf("observation = %+v, position = %+v, want state %v, id %q, entity %q and version %d",
			got, got.position, state, id, entity, version)
	}
}

func awaitState(t *testing.T, states <-chan dialogObservation, wanted event.State) dialogObservation {
	t.Helper()
	for range 12 {
		got := awaitValue(t, states)
		if got.state == wanted {
			return got
		}
	}
	t.Fatalf("usage never reported %v", wanted)
	return dialogObservation{}
}

func captureState(sub *dialogevent.Subscriber, change event.StateEvent) dialogObservation {
	return dialogObservation{
		state: change.State, key: change.Dialog,
		position: sub.StatusFor(change.Dialog).Position,
		document: sub.DocumentFor(change.Dialog),
	}
}

func TestDialogSubscriberCandidateCommitAndGracefulRemoval(t *testing.T) {
	states := make(chan dialogObservation, 12)
	type candidateObservation struct {
		dialogObservation
		prior    event.State
		incoming *dialogevent.Document
	}
	candidates := make(chan candidateObservation, 12)
	written := make(chan uint32, 12)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	header, err := sip.NewGenericHeader([]byte("X-Dialog-Fixture"), []byte("send-in-every-request"))
	if err != nil {
		t.Fatal(err)
	}
	f := startDialogClient(t, dialogevent.SubscriberOptions{
		Headers: []sip.Header{header},
		OnNotify: func(sub *dialogevent.Subscriber, in dialogevent.NotifyEvent) event.NotifyResponse {
			info := sub.Info()
			observation := dialogObservation{
				state: info.State, key: info.Dialog, position: sub.Status().Position,
				document: sub.DocumentFor(in.Dialog),
			}
			candidates <- candidateObservation{observation, in.Prior, in.Document}
			if observation.position != nil && observation.position.Dialog.ID == "denied" {
				select {
				case <-gate:
				case <-time.After(peerWait):
				}
				return event.NotifyResponse{StatusCode: 406}
			}
			return event.NotifyResponse{}
		},
		OnState: func(sub *dialogevent.Subscriber, change event.StateEvent) {
			states <- captureState(sub, change)
		},
		OnTransaction: func(_ *dialogevent.Subscriber, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
			if tx != nil && change.Kind == sipforge.TransactionTransmit && change.StatusCode >= 200 {
				info := tx.Info()
				if string(info.Method.Token()) == "NOTIFY" {
					written <- info.CSeq
				}
			}
		},
	})
	t.Cleanup(release)
	identity := headerValue(t, f.initial, sip.HeaderEvent)
	_, eventHeader, _ := f.initial.FindHeaderByType(sip.HeaderEvent, 0)
	parsedIdentity, ok := eventHeader.Event()
	if !ok || string(parsedIdentity.Name) != "dialog" || len(parsedIdentity.ID) == 0 {
		t.Fatalf("default Event identity did not contain opaque ID: %q", identity)
	}
	requireSubscribe(t, f.initial, identity, "send-in-every-request", 60)
	awaitState(t, states, event.Accepted)
	f.notify(t, 1, "A", identity, "active;expires=60", "Application/Dialog-Info+XML; charset=UTF-8",
		documentXML(dialogInfoEntity, "7", "full", dialogXML("early", "early")+dialogXML("ignored-by-projection", "confirmed")))
	first := awaitValue(t, candidates)
	requireObservation(t, first.dialogObservation, event.Accepted, "early", dialogInfoEntity, 7)
	if first.prior != event.Accepted || first.incoming == nil || first.incoming.Version() != 7 || first.position.Dialog.State != "early" {
		t.Fatalf("incoming observation = %+v, position = %+v", first, first.position)
	}
	f.peer.final(t, 200, "1 NOTIFY")
	requireObservation(t, awaitState(t, states, event.Active), event.Active, "early", dialogInfoEntity, 7)
	if got := awaitValue(t, written); got != 1 {
		t.Fatalf("written CSeq = %d, want 1", got)
	}

	f.notify(t, 2, "A", identity, "active;expires=59", dialogInfoMedia,
		documentXML(dialogInfoEntity, "8", "full", dialogXML("denied", "confirmed")))
	denied := awaitValue(t, candidates)
	requireObservation(t, denied.dialogObservation, event.Active, "denied", dialogInfoEntity, 8)
	requireObservation(t, dialogObservation{
		state: f.subscriber.Info().State, position: f.subscriber.Status().Position,
		document: f.subscriber.DocumentFor(denied.key),
	}, event.Active, "early", dialogInfoEntity, 7)
	release()
	f.peer.final(t, 406, "2 NOTIFY")
	if got := awaitValue(t, written); got != 2 {
		t.Fatalf("written CSeq = %d, want 2", got)
	}
	if doc := f.subscriber.DocumentFor(denied.key); doc == nil || doc.Version() != 7 {
		t.Fatalf("rejected candidate changed the document to %v", doc)
	}
	for i, rejected := range []struct{ media, body string }{
		{"text/plain", documentXML(dialogInfoEntity, "8", "full", "")},
		{dialogInfoMedia, "<not-dialog-info/>"},
	} {
		seq := i + 3
		f.notify(t, seq, "A", identity, "active;expires=59", rejected.media, rejected.body)
		response := f.peer.final(t, 488, fmt.Sprintf("%d NOTIFY", seq))
		if got := headerValue(t, response, sip.HeaderAccept); got != dialogInfoMedia {
			t.Fatalf("488 Accept = %q", got)
		}
		if got := awaitValue(t, written); got != uint32(seq) {
			t.Fatalf("written CSeq = %d, want %d", got, seq)
		}
	}

	const emptyEntity = "sip:empty@example.test"
	f.notify(t, 5, "A", identity, "active;expires=58", dialogInfoMedia, documentXML(emptyEntity, "9", "full", ""))
	requireObservation(t, awaitValue(t, candidates).dialogObservation, event.Active, "", emptyEntity, 9)
	f.peer.final(t, 200, "5 NOTIFY")
	active := awaitState(t, states, event.Active)
	requireObservation(t, active, event.Active, "", emptyEntity, 9)

	refresh, err := f.subscriber.PrepareSubscribe(event.SubscribeOptions{Dialog: active.key, HasExpires: true, Expires: 45})
	if err != nil {
		t.Fatal(err)
	}
	requireSubscribe(t, refresh.Message(), identity, "send-in-every-request", 45)
	refresh.Release()
	end := f.send(t, event.SubscribeOptions{Dialog: active.key, HasExpires: true})
	requireSubscribe(t, end, identity, "send-in-every-request", 0)
	f.peer.reply(t, end, headerValue(t, end, sip.HeaderTo), "Expires: 0\r\n")
	f.notify(t, 6, "A", identity, "terminated;reason=timeout", "", "")
	terminal := awaitValue(t, candidates)
	if terminal.incoming != nil {
		t.Fatal("bodyless notification supplied a new document")
	}
	requireObservation(t, terminal.dialogObservation, event.Active, "", emptyEntity, 9)
	f.peer.final(t, 200, "6 NOTIFY")
	requireObservation(t, awaitState(t, states, event.Terminated), event.Terminated, "", emptyEntity, 9)
	f.subscriber.Close()
	if first.incoming.Version() != 7 || first.incoming.Status().Position.Dialog.ID != "early" || denied.position.Dialog.ID != "denied" {
		t.Fatal("owned callback data changed after later notifications and teardown")
	}
}

func TestDialogSubscriberForksAndRetiresLocally(t *testing.T) {
	t.Run("commits without receive callback and retires silently", func(t *testing.T) {
		checkDialogForking(t, false)
	})
	t.Run("scoped receive callback and local terminal reports", func(t *testing.T) {
		checkDialogForking(t, true)
	})
}

func TestDialogSubscriberPreservesSnapshotWhenFinalWriteIsVetoed(t *testing.T) {
	states := make(chan dialogObservation, 8)
	retired := make(chan struct{}, 2)
	f := startDialogClient(t, dialogevent.SubscriberOptions{
		OnState: func(sub *dialogevent.Subscriber, change event.StateEvent) {
			states <- captureState(sub, change)
		},
		OnTransaction: func(_ *dialogevent.Subscriber, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
			if tx != nil && change.State == sipforge.TransactionTerminated {
				info := tx.Info()
				if info.CSeq == 2 && string(info.Method.Token()) == "NOTIFY" {
					retired <- struct{}{}
				}
			}
		},
	})
	awaitState(t, states, event.Accepted)
	identity := headerValue(t, f.initial, sip.HeaderEvent)
	f.notify(t, 1, "A", identity, "active;expires=60", dialogInfoMedia,
		documentXML(dialogInfoEntity, "2", "full", dialogXML("committed", "early")))
	f.peer.final(t, 200, "1 NOTIFY")
	original := awaitState(t, states, event.Active)
	requireObservation(t, original, event.Active, "committed", dialogInfoEntity, 2)

	atWrite := make(chan struct{}, 1)
	_, err := f.peer.endpoint.RegisterModule(sipforge.Module{
		Name: "dialog-veto-notify-response",
		EncodedResponse: func(out *sipforge.SendContext) error {
			message := out.Message()
			_, header, ok := message.FindHeaderByType(sip.HeaderCSeq, 0)
			if ok && message.StatusCode() == 200 && string(header.Value()) == "2 NOTIFY" {
				atWrite <- struct{}{}
				return errors.New("fixture vetoes the encoded response")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.notify(t, 2, "A", identity, "active;expires=59", dialogInfoMedia,
		documentXML(dialogInfoEntity, "3", "full", dialogXML("unwritten", "confirmed")))
	awaitValue(t, atWrite)
	awaitValue(t, retired)
	f.peer.expectQuiet(t)
	requireObservation(t, dialogObservation{
		state: f.subscriber.Info().State, position: f.subscriber.Status().Position,
		document: f.subscriber.DocumentFor(original.key),
	}, event.Active, "committed", dialogInfoEntity, 2)
	f.notify(t, 3, "A", identity, "active;expires=58", dialogInfoMedia,
		documentXML(dialogInfoEntity, "4", "full", dialogXML("replacement", "confirmed")))
	f.peer.final(t, 200, "3 NOTIFY")
	requireObservation(t, awaitState(t, states, event.Active), event.Active, "replacement", dialogInfoEntity, 4)
}

func checkDialogForking(t *testing.T, withReceiveCallback bool) {
	t.Helper()
	states := make(chan dialogObservation, 12)
	type forkCandidate struct {
		dialogObservation
		otherID string
	}
	candidates := make(chan forkCandidate, 2)
	options := dialogevent.SubscriberOptions{
		OmitEventID: true,
		OnState: func(sub *dialogevent.Subscriber, change event.StateEvent) {
			states <- captureState(sub, change)
		},
	}
	if withReceiveCallback {
		options.OnNotify = func(sub *dialogevent.Subscriber, incoming dialogevent.NotifyEvent) event.NotifyResponse {
			got := forkCandidate{dialogObservation: dialogObservation{
				state: sub.Info().State, key: sub.Info().Dialog, position: sub.Status().Position,
				document: sub.DocumentFor(sipforge.DialogKey{}),
			}}
			if incoming.Dialog.RemoteTag == "B" {
				other := incoming.Dialog
				other.RemoteTag = "A"
				if position := sub.StatusFor(other).Position; position != nil {
					got.otherID = position.Dialog.ID
				}
			}
			candidates <- got
			return event.NotifyResponse{}
		}
	}
	f := startDialogClient(t, options)
	if got := headerValue(t, f.initial, sip.HeaderEvent); got != "dialog" {
		t.Fatalf("initial Event = %q", got)
	}
	awaitState(t, states, event.Accepted)
	f.notify(t, 1, "A", "dialog;id=adopt-A", "active;expires=60", dialogInfoMedia,
		documentXML(dialogInfoEntity, "9", "full", dialogXML("A-first", "confirmed")))
	f.peer.final(t, 200, "1 NOTIFY")
	if withReceiveCallback {
		requireObservation(t, awaitValue(t, candidates).dialogObservation, event.Accepted, "A-first", dialogInfoEntity, 9)
	}
	first := awaitState(t, states, event.Active)
	requireObservation(t, first, event.Active, "A-first", dialogInfoEntity, 9)
	f.notify(t, 1, "B", "dialog;id=adopt-B", "active;expires=60", dialogInfoMedia,
		documentXML("sip:branch-b@example.test", "1", "full", dialogXML("B-first", "early")))
	f.peer.final(t, 200, "1 NOTIFY")
	if withReceiveCallback {
		candidate := awaitValue(t, candidates)
		requireObservation(t, candidate.dialogObservation, event.Accepted, "B-first", "sip:branch-b@example.test", 1)
		if candidate.key.RemoteTag != "B" || candidate.otherID != "A-first" {
			t.Fatalf("fork callback observed branch %+v and other dialog ID %q", candidate.key, candidate.otherID)
		}
	}
	second := awaitState(t, states, event.Active)
	requireObservation(t, second, event.Active, "B-first", "sip:branch-b@example.test", 1)
	if first.key.RemoteTag != "A" || second.key.RemoteTag != "B" || len(f.subscriber.Branches()) != 2 {
		t.Fatalf("fork keys = %+v and %+v, branches %+v", first.key, second.key, f.subscriber.Branches())
	}
	for _, branch := range []struct {
		key     sipforge.DialogKey
		id      string
		version uint32
	}{
		{first.key, "A-first", 9},
		{second.key, "B-first", 1},
	} {
		got, ok := f.subscriber.InfoFor(branch.key)
		status := f.subscriber.StatusFor(branch.key)
		if !ok || status.Position == nil || status.Position.Dialog.ID != branch.id || f.subscriber.DocumentFor(branch.key).Version() != branch.version {
			t.Fatalf("branch %s = %+v, status %+v", branch.key.RemoteTag, got, status)
		}
		draft, err := f.subscriber.PrepareSubscribe(event.SubscribeOptions{Dialog: branch.key, HasExpires: true, Expires: 60})
		if err != nil {
			t.Fatal(err)
		}
		requireSubscribe(t, draft.Message(), "dialog;id=adopt-"+branch.key.RemoteTag, "", 60)
		draft.Release()
	}
	f.subscriber.Terminate(withReceiveCallback)
	f.subscriber.Terminate(withReceiveCallback)
	f.peer.expectQuiet(t)
	wantTerminal := map[string]bool{"A": true, "B": true}
	if withReceiveCallback {
		for range 2 {
			ended := awaitValue(t, states)
			if ended.state != event.Terminated || !wantTerminal[ended.key.RemoteTag] {
				t.Fatalf("local termination report = %+v", ended)
			}
			delete(wantTerminal, ended.key.RemoteTag)
		}
	}
	select {
	case unexpected := <-states:
		t.Fatalf("unexpected state callback after local termination: %+v", unexpected)
	default:
	}
	for _, key := range []sipforge.DialogKey{first.key, second.key} {
		if info, known := f.subscriber.InfoFor(key); !known || info.State != event.Terminated {
			t.Fatalf("locally terminated branch = %+v, %t", info, known)
		}
	}
	if len(f.subscriber.Branches()) != 0 {
		t.Fatalf("closed subscriber still has live branches: %+v", f.subscriber.Branches())
	}
	if draft, err := f.subscriber.PrepareSubscribe(event.SubscribeOptions{Dialog: first.key}); err == nil {
		draft.Release()
		t.Fatal("closed usage prepared another request")
	}
	f.notify(t, 2, "A", "dialog;id=adopt-A", "active;expires=59", dialogInfoMedia,
		documentXML(dialogInfoEntity, "10", "full", dialogXML("after-close", "terminated")))
	f.peer.final(t, 481, "2 NOTIFY")
}
