package event_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

const publicationMedia = "application/pidf+xml"

type publicationFixture struct {
	endpoint  *sipforge.Endpoint
	transport *sipforge.Transport
	peer      *net.UDPConn
	client    *event.PublicationClient
	token     any
	completed chan publicationCompletion
}

type publicationCompletion struct {
	client *event.PublicationClient
	result event.PublicationResult
}

func newPublicationFixture(t *testing.T, timers sipforge.TransactionTimers, options event.PublicationOptions) *publicationFixture {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true,
		TransactionTimers:  timers,
		ReferenceDiagnostics: &sipforge.ReferenceDiagnosticsOptions{
			MaxEntries: 128,
			Report: func(report sipforge.ReferenceReport) {
				if len(report.References) != 0 || report.Omitted != 0 {
					t.Errorf("publication reference report after teardown: %+v", report)
				}
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	peer, transport := newSubscribePeer(t, endpoint)
	f := &publicationFixture{
		endpoint: endpoint, transport: transport, peer: peer, completed: make(chan publicationCompletion, 16),
	}
	if options.Event == nil {
		options.Event = []byte("presence")
	}
	if options.TargetText == nil {
		options.TargetText = []byte(fmt.Sprintf("sip:resource@%s", peer.LocalAddr()))
	}
	if options.FromText == nil {
		options.FromText = []byte("<sip:publisher@publisher.example.test>")
	}
	if options.ToText == nil {
		options.ToText = []byte("<sip:recipient@recipient.example.test>")
	}
	if options.Token == nil {
		options.Token = &struct{ name string }{"publication fixture"}
	}
	f.token = options.Token
	callback := options.OnComplete
	options.OnComplete = func(client *event.PublicationClient, result event.PublicationResult) {
		f.completed <- publicationCompletion{client, result}
		if callback != nil {
			callback(client, result)
		}
	}
	f.client, err = event.NewPublicationClient(endpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.client.Close)
	return f
}

func preparePublication(t *testing.T, client *event.PublicationClient, operation event.PublicationOperation, content string) *event.PublicationRequest {
	t.Helper()
	draft, err := client.PreparePublish(operation)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if draft.Message() != nil {
			draft.Release()
		}
	})
	if content != "" {
		body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("pidf+xml")}, []byte(content))
		if err != nil {
			t.Fatal(err)
		}
		if err := draft.Message().SetBody(body); err != nil {
			t.Fatal(err)
		}
	}
	return draft
}

func (f *publicationFixture) send(t *testing.T, draft *event.PublicationRequest) *sip.Message {
	t.Helper()
	if err := f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{Transport: f.transport}); err != nil {
		t.Fatal(err)
	}
	if draft.Message() != nil {
		t.Fatal("accepted publication did not consume its submitted reference")
	}
	_, request := readPublication(t, f.peer, f.transport)
	return request
}

func readPublication(t *testing.T, peer *net.UDPConn, transport *sipforge.Transport) ([]byte, *sip.Message) {
	t.Helper()
	wire, request := subscribePeerRead(t, peer, transport.LocalAddr())
	if !request.IsRequest() || string(request.Method().Token()) != "PUBLISH" {
		t.Fatalf("unexpected publication packet: %q", wire)
	}
	_, cseq, found := request.FindHeaderByType(sip.HeaderCSeq, 0)
	number, method, valid := cseq.CSeq()
	if !found || !valid || number == 0 || !method.Equal(request.Method()) {
		t.Fatalf("invalid PUBLISH CSeq: %q", wire)
	}
	return wire, request
}

func replyPublication(t *testing.T, peer *net.UDPConn, transport *sipforge.Transport, request *sip.Message, code int, reason, extra string) {
	t.Helper()
	to := eventValue(t, request, sip.HeaderTo)
	if code > 100 && !strings.Contains(to, ";tag=") {
		to += ";tag=compositor"
	}
	wire := fmt.Appendf(nil, "SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
		code, reason, eventValue(t, request, sip.HeaderVia), eventValue(t, request, sip.HeaderFrom), to,
		eventValue(t, request, sip.HeaderCallID), eventValue(t, request, sip.HeaderCSeq), extra)
	subscribePeerWrite(t, peer, transport.LocalAddr(), wire)
}

func (f *publicationFixture) complete(t *testing.T, operation event.PublicationOperation, status int) event.PublicationResult {
	t.Helper()
	got := waitEventValue(t, f.completed)
	if got.client != f.client || got.result.Operation != operation || got.result.Token != f.token {
		t.Fatalf("completion did not identify submitted publication: %+v", got)
	}
	if got.result.Err != nil || got.result.StatusCode != status || got.result.Response == nil ||
		got.result.Response.StatusCode() != status {
		t.Fatalf("completion does not expose a received %d: %+v", status, got.result)
	}
	waitPublicationLifecycleIdle(t, f.client)
	return got.result
}

func (f *publicationFixture) grant(t *testing.T, operation event.PublicationOperation, request *sip.Message, tag string, expiry uint32) event.PublicationResult {
	t.Helper()
	replyPublication(t, f.peer, f.transport, request, 200, "Published",
		fmt.Sprintf("SIP-ETag: %s\r\nExpires: %d\r\n", tag, expiry))
	return f.complete(t, operation, 200)
}

func checkPublicationCondition(t *testing.T, request sipforge.MessageView, want string) {
	t.Helper()
	var values []string
	for i := range request.HeaderCount() {
		row, _ := request.HeaderAt(i)
		if strings.EqualFold(string(row.WireName()), "SIP-If-Match") {
			values = append(values, string(row.Value()))
		}
	}
	if want == "" && len(values) != 0 || want != "" && (len(values) != 1 || values[0] != want) {
		t.Fatalf("SIP-If-Match values = %q, want %q", values, want)
	}
}

func checkPublicationBody(t *testing.T, request *sip.Message, want string) {
	t.Helper()
	body := request.Body()
	var got string
	if body != nil {
		got = string(body.Bytes())
	}
	if got != want {
		t.Fatalf("PUBLISH body = %q, want %q", got, want)
	}
	if want == "" {
		if _, _, exists := request.FindHeaderByType(sip.HeaderContentType, 0); exists {
			t.Fatal("bodyless PUBLISH contains Content-Type")
		}
	} else if field := eventValue(t, request, sip.HeaderContentType); field != publicationMedia {
		t.Fatalf("PUBLISH Content-Type = %q", field)
	}
}

func publicationParty(t *testing.T, request *sip.Message, field sip.HeaderType) *sip.AddressHeader {
	t.Helper()
	_, row, found := request.FindHeaderByType(field, 0)
	address, ok := row.Address()
	if !found || !ok {
		t.Fatalf("PUBLISH has no typed party header %v", field)
	}
	return address
}

func TestPublicationConfigurationOwnsAddressesEventAndPreference(t *testing.T) {
	target := []byte("sip:room-47@resource.example.test")
	from := []byte("<sip:publisher@publisher.example.test>")
	to := []byte("<sip:recipient@recipient.example.test>")
	packageName := []byte("presence")
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{
		TargetText: target, FromText: from, ToText: to, Event: packageName, Expires: 90, HasExpires: true,
	})
	clear(target)
	clear(from)
	clear(to)
	clear(packageName)
	draft := preparePublication(t, f.client, event.PublicationInitial, "")
	message := draft.Message()
	for _, tc := range []struct {
		got  *sip.URI
		want string
	}{
		{message.RequestURI(), "sip:room-47@resource.example.test"},
		{publicationParty(t, message, sip.HeaderFrom).URI(), "sip:publisher@publisher.example.test"},
		{publicationParty(t, message, sip.HeaderTo).URI(), "sip:recipient@recipient.example.test"},
	} {
		if got := subscriberTarget(t, tc.got); got != tc.want {
			t.Fatalf("retained publication address = %q, want %q", got, tc.want)
		}
	}
	if !message.IsRequest() || string(message.Method().Token()) != "PUBLISH" || string(eventField(t, message).Name) != "presence" {
		t.Fatalf("prepared publication = %+v", message)
	}
	_, cseq, _ := message.FindHeaderByType(sip.HeaderCSeq, 0)
	number, method, valid := cseq.CSeq()
	if !valid || number == 0 || string(method.Token()) != "PUBLISH" {
		t.Fatalf("prepared CSeq = %d %s, valid=%t", number, method.Token(), valid)
	}
	if _, _, found := message.FindHeaderByType(sip.HeaderContact, 0); found {
		t.Fatal("prepared PUBLISH contains a default Contact")
	}
	checkPublicationBody(t, message, "")
	checkPublicationCondition(t, message, "")
	requireSubscribeExpiry(t, message, 90)
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationRejectsEachMalformedAddress(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	for _, field := range []string{"target", "from", "to"} {
		t.Run(field, func(t *testing.T) {
			options := event.PublicationOptions{
				Event: []byte("presence"), TargetText: []byte("sip:resource@example.test"),
				FromText: []byte("<sip:publisher@example.test>"), ToText: []byte("<sip:recipient@example.test>"),
				OnComplete: func(*event.PublicationClient, event.PublicationResult) {},
			}
			bad := []byte("sip:missing@[broken")
			switch field {
			case "target":
				options.TargetText = bad
			case "from":
				options.FromText = bad
			case "to":
				options.ToText = bad
			}
			client, err := event.NewPublicationClient(endpoint, options)
			if client != nil {
				client.Close()
			}
			if !errors.Is(err, event.ErrInvalidPublicationURI) {
				t.Fatalf("malformed %s initialization error = %v", field, err)
			}
		})
	}
}

func TestPublicationOperationsUseCurrentOpaqueConditionAtDispatch(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	operation := event.PublicationInitial
	initial := f.send(t, preparePublication(t, f.client, operation, "<presence>first</presence>"))
	checkPublicationBody(t, initial, "<presence>first</presence>")
	checkPublicationCondition(t, initial, "")
	requireSubscribeExpiry(t, initial, 90)
	f.grant(t, operation, initial, "First-token", 60)

	operation = event.PublicationModify
	saved := preparePublication(t, f.client, operation, "<presence>changed</presence>")
	if err := f.client.SetExpires(120, true); err != nil {
		t.Fatal(err)
	}
	refresh := f.send(t, preparePublication(t, f.client, event.PublicationRefresh, ""))
	checkPublicationBody(t, refresh, "")
	checkPublicationCondition(t, refresh, "First-token")
	requireSubscribeExpiry(t, refresh, 120)
	f.grant(t, event.PublicationRefresh, refresh, "AbC-7.x", 80)

	modify := f.send(t, saved)
	checkPublicationBody(t, modify, "<presence>changed</presence>")
	checkPublicationCondition(t, modify, "AbC-7.x")
	requireSubscribeExpiry(t, modify, 90)
	initialBranch, _ := publicationVia(t, initial).Branch()
	modifyBranch, _ := publicationVia(t, modify).Branch()
	if eventValue(t, modify, sip.HeaderCallID) == eventValue(t, initial, sip.HeaderCallID) ||
		bytes.Equal(initialBranch, modifyBranch) || !bytes.HasPrefix(modifyBranch, []byte("z9hG4bK")) {
		t.Fatal("independent modification reused the initial Call-ID or Via")
	}
	f.grant(t, operation, modify, "Updated_7.z", 70)

	operation = event.PublicationRemove
	remove := f.send(t, preparePublication(t, f.client, operation, ""))
	checkPublicationBody(t, remove, "")
	checkPublicationCondition(t, remove, "Updated_7.z")
	requireSubscribeExpiry(t, remove, 0)
	got := f.grant(t, operation, remove, "Unused-removal", 0)
	if !got.HasGrant || got.Grant != 0 || len(got.EntityTag) != 0 || !got.Deadline.IsZero() {
		t.Fatalf("successful removal exposed a usable grant or lost explicit zero: %+v", got)
	}
	if info := f.client.Info(); len(info.EntityTag) != 0 || !info.Deadline.IsZero() || info.Expires != 120 {
		t.Fatalf("removal left usable condition or changed preference: %+v", info)
	}
}

func publicationVia(t *testing.T, message *sip.Message) *sip.ViaHeader {
	t.Helper()
	_, field, found := message.FindHeaderByType(sip.HeaderVia, 0)
	value, ok := field.Via()
	if !found || !ok {
		t.Fatal("wire PUBLISH lacks a typed top Via")
	}
	return value
}

func publicationHeaderValues(message sipforge.MessageView, name string) []string {
	var values []string
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if strings.EqualFold(string(row.WireName()), name) {
			values = append(values, string(row.Value()))
		}
	}
	return values
}

func TestPublicationKeepsRoutesAndHeadersAfterTaggedResponse(t *testing.T) {
	nextHop, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer nextHop.Close()
	first := []byte(fmt.Sprintf("<sip:first@%s;lr>", nextHop.LocalAddr()))
	second := []byte("<sip:second@127.0.0.1:5061;lr>")
	routeValues := []string{string(first), string(second)}
	var routes []sip.Header
	for _, value := range [][]byte{first, second} {
		row, _, err := sip.ParseHeaderValue([]byte("Route"), value)
		if err != nil {
			t.Fatal(err)
		}
		routes = append(routes, row)
	}
	old, err := sip.BorrowGenericHeader([]byte("X-Publication-Policy"), []byte("old"))
	if err != nil {
		t.Fatal(err)
	}
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Routes: routes, Headers: []sip.Header{old}})
	clear(first)
	clear(second)
	clear(routes)
	var replacements []sip.Header
	values := [][]byte{[]byte("new-first"), []byte("new-second")}
	for _, value := range values {
		row, err := sip.BorrowGenericHeader([]byte("X-Publication-Policy"), value)
		if err != nil {
			t.Fatal(err)
		}
		replacements = append(replacements, row)
	}
	if err := f.client.SetHeaders(replacements); err != nil {
		t.Fatal(err)
	}
	for _, value := range values {
		clear(value)
	}
	clear(replacements)
	draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	local, err := sip.BorrowGenericHeader([]byte("X-Only-This-Publish"), []byte("local"))
	if err != nil {
		t.Fatal(err)
	}
	if err := draft.Message().AppendHeader(local); err != nil {
		t.Fatal(err)
	}
	checkWire := func(req *sip.Message, perRequest bool) {
		t.Helper()
		if got, want := subscriberTarget(t, req.RequestURI()), fmt.Sprintf("sip:resource@%s", f.peer.LocalAddr()); got != want {
			t.Fatalf("PUBLISH target = %q, want %q", got, want)
		}
		if got := strings.ReplaceAll(strings.Join(publicationHeaderValues(req, "Route"), ","), ", ", ","); got != strings.Join(routeValues, ",") {
			t.Fatalf("PUBLISH route order = %q, want %q", got, routeValues)
		}
		if got := publicationHeaderValues(req, "X-Publication-Policy"); strings.Join(got, ",") != "new-first,new-second" {
			t.Fatalf("configured header replacement = %q", got)
		}
		if got := publicationHeaderValues(req, "X-Only-This-Publish"); perRequest && strings.Join(got, ",") != "local" || !perRequest && len(got) != 0 {
			t.Fatalf("individual prepared request header = %q, expected presence=%t", got, perRequest)
		}
		if tag, present := publicationParty(t, req, sip.HeaderTo).Tag(); present {
			t.Fatalf("out-of-dialog PUBLISH has To tag %q", tag)
		}
		if _, _, found := req.FindHeaderByType(sip.HeaderExpires, 0); found {
			t.Fatal("PUBLISH sent a configured Expires with a server-selected lifetime")
		}
	}
	if err := f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{Transport: f.transport}); err != nil {
		t.Fatal(err)
	}
	_, initial := readPublication(t, nextHop, f.transport)
	checkWire(initial, true)
	replyPublication(t, nextHop, f.transport, initial, 200, "Published",
		fmt.Sprintf("Expires: 60\r\nSIP-ETag: routed-first\r\nContact: <sip:other@%s>\r\nRecord-Route: <sip:ignored@%s;lr>\r\n", f.peer.LocalAddr(), f.peer.LocalAddr()))
	f.complete(t, event.PublicationInitial, 200)
	tag, _ := publicationParty(t, initial, sip.HeaderFrom).Tag()
	key := sipforge.DialogKey{CallID: eventValue(t, initial, sip.HeaderCallID), LocalTag: string(tag), RemoteTag: "compositor"}
	if dialog := f.endpoint.FindDialog(key); dialog != nil {
		dialog.Release()
		t.Fatalf("PUBLISH response established a dialog: %+v", key)
	}

	refresh := preparePublication(t, f.client, event.PublicationRefresh, "")
	if err := f.client.SendPublish(t.Context(), refresh, event.PublicationSendOptions{Transport: f.transport}); err != nil {
		t.Fatal(err)
	}
	_, later := readPublication(t, nextHop, f.transport)
	checkWire(later, false)
	checkPublicationCondition(t, later, "routed-first")
	replyPublication(t, nextHop, f.transport, later, 200, "Published", "Expires: 50\r\nSIP-ETag: routed-second\r\n")
	f.complete(t, event.PublicationRefresh, 200)
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationScopesAndClearsViaOverride(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	other, err := f.endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	override := sipforge.PublishedAddress{Host: "published.example.test", Port: 5089}
	if err := f.client.SetViaSentBy(f.transport, override); err != nil {
		t.Fatal(err)
	}
	for index, tc := range []struct {
		selected  *sipforge.Transport
		addr      sipforge.PublishedAddress
		operation event.PublicationOperation
		content   string
	}{
		{selected: f.transport, addr: override, operation: event.PublicationInitial, content: "<presence/>"},
		{selected: other, addr: other.PublishedAddr(), operation: event.PublicationRefresh},
		{selected: f.transport, addr: f.transport.PublishedAddr(), operation: event.PublicationRefresh},
	} {
		if index == 2 {
			if err := f.client.SetViaSentBy(nil, sipforge.PublishedAddress{}); err != nil {
				t.Fatal(err)
			}
		}
		draft := preparePublication(t, f.client, tc.operation, tc.content)
		if err := f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{Transport: tc.selected}); err != nil {
			t.Fatal(err)
		}
		_, request := readPublication(t, f.peer, tc.selected)
		via := publicationVia(t, request)
		port, present := via.SentByPort()
		if got := string(via.SentByHost()); got != tc.addr.Host || !present || port != tc.addr.Port {
			t.Fatalf("send %d Via sent-by = %s:%d present=%t, want %+v", index+1, got, port, present, tc.addr)
		}
		replyPublication(t, f.peer, tc.selected, request, 200, "Published",
			fmt.Sprintf("SIP-ETag: via-%d\r\nExpires: 60\r\n", index+1))
		f.complete(t, tc.operation, 200)
	}
}

func TestPublicationSerializesThroughProvisionalAndReplaysNativeIdentity(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{T1: 80 * time.Millisecond}, event.PublicationOptions{DisableQueue: true})
	method, err := sip.NewMethod([]byte("PUBLISH"))
	if err != nil {
		t.Fatal(err)
	}
	type observed struct {
		key sipforge.TransactionKey
		err error
	}
	provisional := make(chan observed, 1)
	_, err = f.endpoint.RegisterModule(sipforge.Module{
		Name: "observe-publication-provisional-key", Priority: -1,
		ReceiveResponse: func(in *sipforge.ReceiveContext) bool {
			if in.Message().StatusCode() == 180 {
				key, err := in.TransactionKey(sipforge.TransactionClient, method)
				provisional <- observed{key, err}
			}
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := preparePublication(t, f.client, event.PublicationInitial, "<presence>first</presence>")
	if err := f.client.SendPublish(t.Context(), initial, event.PublicationSendOptions{Transport: f.transport}); err != nil {
		t.Fatal(err)
	}
	original, request := readPublication(t, f.peer, f.transport)
	replayed, _ := readPublication(t, f.peer, f.transport)
	if !bytes.Equal(original, replayed) {
		t.Fatalf("native PUBLISH retransmission changed wire identity: first=%q replay=%q", original, replayed)
	}
	replyPublication(t, f.peer, f.transport, request, 180, "Working", "")
	progress := waitEventValue(t, provisional)
	if progress.err != nil {
		t.Fatal(progress.err)
	}
	deadline := time.NewTimer(eventPeerWait)
	defer deadline.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		if tx := f.endpoint.FindTransaction(progress.key); tx != nil {
			info := tx.Info()
			tx.Release()
			if info.State == sipforge.TransactionProceeding && info.StatusCode == 180 {
				break
			}
		}
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatal("PUBLISH transaction did not process the provisional response")
		}
	}

	overlap := preparePublication(t, f.client, event.PublicationInitial, "<presence>overlap</presence>")
	err = f.client.SendPublish(t.Context(), overlap, event.PublicationSendOptions{Transport: f.transport})
	if !errors.Is(err, event.ErrPublicationBusy) || overlap.Message() == nil || !f.client.Info().Busy {
		t.Fatalf("overlapping operation error = %v, live draft=%t, info=%+v", err, overlap.Message() != nil, f.client.Info())
	}
	if err := f.peer.SetReadDeadline(time.Now().Add(35 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4096)
	for {
		n, _, err := f.peer.ReadFromUDPAddrPort(buffer)
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			break
		}
		if err != nil || !bytes.Equal(buffer[:n], original) {
			t.Fatalf("an overlapping operation sent a new packet %q, read error=%v", buffer[:n], err)
		}
	}
	select {
	case unexpected := <-f.completed:
		t.Fatalf("provisional response or busy rejection completed the publication: %+v", unexpected)
	default:
	}
	f.grant(t, event.PublicationInitial, request, "serialized", 60)
	if f.client.Info().Busy {
		t.Fatal("successful final response did not release the outstanding slot")
	}
	refresh := f.send(t, preparePublication(t, f.client, event.PublicationRefresh, ""))
	checkPublicationCondition(t, refresh, "serialized")
	f.grant(t, event.PublicationRefresh, refresh, "serialized-next", 60)
}

func TestPublicationRejectsTransmitHookEditsToConditionOrBodyShape(t *testing.T) {
	emptyBody, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("pidf+xml")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		operation event.PublicationOperation
		content   string
		edit      func(*sip.Message) error
	}{
		{
			name: "replace sole condition", operation: event.PublicationRefresh,
			edit: func(m *sip.Message) error {
				index, _, found := m.FindHeaderByName([]byte("SIP-If-Match"), nil, 0)
				if !found {
					return errors.New("publication did not supply a condition before transmit hooks")
				}
				override, err := sip.NewGenericHeader([]byte("SIP-If-Match"), []byte("not-the-granted-tag"))
				if err != nil {
					return err
				}
				return m.ReplaceHeader(index, override)
			},
		},
		{
			name: "remove required body", operation: event.PublicationModify, content: "<presence>new</presence>",
			edit: func(m *sip.Message) error { return m.SetBody(nil) },
		},
		{
			name: "replace required body with empty typed content", operation: event.PublicationModify, content: "<presence>new</presence>",
			edit: func(m *sip.Message) error { return m.SetBody(emptyBody) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
			initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
			original := f.grant(t, event.PublicationInitial, initial, "granted-condition", 60)
			var altered atomic.Bool
			_, err := f.endpoint.RegisterModule(sipforge.Module{
				Name: "change-publication-request-in-transmit",
				TransmitRequest: func(out *sipforge.SendContext) error {
					if err := tc.edit(out.Message()); err != nil {
						return err
					}
					altered.Store(true)
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			draft := preparePublication(t, f.client, tc.operation, tc.content)
			if err := f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{Transport: f.transport}); err != nil {
				if !errors.Is(err, event.ErrInvalidPublication) || draft.Message() == nil {
					t.Fatalf("pre-admission rejection error=%v live draft=%t", err, draft.Message() != nil)
				}
			} else {
				failure := waitEventValue(t, f.completed)
				if failure.client != f.client || failure.result.Operation != tc.operation ||
					!errors.Is(failure.result.Err, event.ErrInvalidPublication) || failure.result.Response != nil ||
					failure.result.StatusCode != 0 || draft.Message() != nil {
					t.Fatalf("accepted but rejected local attempt reported %+v, live draft=%t", failure, draft.Message() != nil)
				}
			}
			if !altered.Load() {
				t.Fatal("test transmit hook did not apply its edit")
			}
			if got := f.client.Info(); got.Busy || string(got.EntityTag) != "granted-condition" || !got.Deadline.Equal(original.Deadline) {
				t.Fatalf("wire rejection changed the existing publication: %+v", got)
			}
			requireQuietSubscribePeer(t, f.peer)
		})
	}
}

func TestPublicationDraftIdentityCannotBeReusedOrSuppliedByCaller(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	original := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	retained := original.Retain()
	if retained == nil {
		t.Fatal("could not retain an independently owned draft reference")
	}
	defer func() {
		if retained.Message() != nil {
			retained.Release()
		}
	}()
	first := f.send(t, original)
	f.grant(t, event.PublicationInitial, first, "first-identity", 60)
	firstID := eventValue(t, first, sip.HeaderCallID)
	firstBranch, _ := publicationVia(t, first).Branch()
	if retained.Message() == nil || eventValue(t, retained.Message(), sip.HeaderCallID) != firstID {
		t.Fatal("settlement changed or released the retained draft")
	}
	if err := f.client.SendPublish(t.Context(), retained, event.PublicationSendOptions{Transport: f.transport}); !errors.Is(err, event.ErrInvalidPublication) ||
		retained.Message() == nil {
		t.Fatalf("replayed retained draft error=%v live=%t", err, retained.Message() != nil)
	}
	requireQuietSubscribePeer(t, f.peer)

	tampered := preparePublication(t, f.client, event.PublicationRefresh, "")
	tamperedID := eventValue(t, tampered.Message(), sip.HeaderCallID)
	sibling := tampered.Retain()
	if sibling == nil {
		t.Fatal("could not retain the second draft")
	}
	defer sibling.Release()
	const callerBranch = "z9hG4bK-caller-supplied"
	if err := tampered.Message().SetTopViaBranch([]byte(callerBranch)); err != nil {
		t.Fatal(err)
	}
	if err := f.client.SendPublish(t.Context(), tampered, event.PublicationSendOptions{Transport: f.transport}); !errors.Is(err, event.ErrInvalidPublication) ||
		tampered.Message() == nil || sibling.Message() == nil {
		t.Fatalf("caller-controlled branch error=%v live draft=%t live sibling=%t", err, tampered.Message() != nil, sibling.Message() != nil)
	}
	requireQuietSubscribePeer(t, f.peer)
	select {
	case unexpected := <-f.completed:
		t.Fatalf("identity rejection completed a new operation: %+v", unexpected)
	default:
	}

	next := f.send(t, preparePublication(t, f.client, event.PublicationRefresh, ""))
	nextBranch, present := publicationVia(t, next).Branch()
	if id := eventValue(t, next, sip.HeaderCallID); id == firstID || id == tamperedID || !present ||
		bytes.Equal(firstBranch, nextBranch) || string(nextBranch) == callerBranch {
		t.Fatalf("fresh draft did not acquire an independent identity: Call-ID=%q branch=%q", id, nextBranch)
	}
	checkPublicationCondition(t, next, "first-identity")
	f.grant(t, event.PublicationRefresh, next, "next-identity", 50)
}

func requireRejectedPublicationWithoutWire(t *testing.T, f *publicationFixture, draft *event.PublicationRequest,
	peer *net.UDPConn, operation event.PublicationOperation, hook bool) {
	t.Helper()
	err := f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{Transport: f.transport})
	if err != nil {
		if !errors.Is(err, event.ErrInvalidPublication) || draft.Message() == nil {
			t.Fatalf("immediate rejection error=%v live draft=%t", err, draft.Message() != nil)
		}
	} else {
		if !hook || draft.Message() != nil {
			t.Fatalf("invalid draft admitted: edited by transmit hook=%t live draft=%t", hook, draft.Message() != nil)
		}
		failure := waitEventValue(t, f.completed)
		if failure.client != f.client || failure.result.Operation != operation || failure.result.Token != f.token ||
			!errors.Is(failure.result.Err, event.ErrInvalidPublication) || failure.result.StatusCode != 0 ||
			failure.result.Response != nil {
			t.Fatalf("invalid transmit-hook output completion = %+v", failure)
		}
	}
	if newInfo := f.client.Info(); newInfo.Busy {
		t.Fatalf("wire rejection retained the outstanding slot: %+v", newInfo)
	}
	requireQuietSubscribePeer(t, peer)
	select {
	case unexpected := <-f.completed:
		t.Fatalf("rejected publication delivered a completion: %+v", unexpected)
	default:
	}
}

func TestPublicationRejectsAddedGRUUOnConditionalTargetOrRoute(t *testing.T) {
	for _, field := range []string{"Request-URI", "Route"} {
		for _, hook := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/TransmitRequest=%t", field, hook), func(t *testing.T) {
				hop, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
				if err != nil {
					t.Fatal(err)
				}
				defer hop.Close()
				routeText := fmt.Sprintf("sip:loose@%s;lr", hop.LocalAddr())
				route, _, err := sip.ParseHeaderValue([]byte("Route"), []byte("<"+routeText+">"))
				if err != nil {
					t.Fatal(err)
				}
				f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{
					Expires: 90, HasExpires: true, Routes: []sip.Header{route},
				})
				first := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
				if err := f.client.SendPublish(t.Context(), first, event.PublicationSendOptions{Transport: f.transport}); err != nil {
					t.Fatal(err)
				}
				_, request := readPublication(t, hop, f.transport)
				replyPublication(t, hop, f.transport, request, 200, "Published", "Expires: 60\r\nSIP-ETag: exact-route\r\n")
				f.complete(t, event.PublicationInitial, 200)
				draft := preparePublication(t, f.client, event.PublicationRefresh, "")
				target, err := sip.ParseURI([]byte(fmt.Sprintf("sip:resource@%s;gr=other", f.peer.LocalAddr())), sip.URIParseOptions{})
				if err != nil {
					t.Fatal(err)
				}
				changedRoute, _, err := sip.ParseHeaderValue([]byte("Route"), []byte("<"+routeText+";gr=other>"))
				if err != nil {
					t.Fatal(err)
				}
				var edited atomic.Bool
				edit := func(message *sip.Message) error {
					var err error
					if field == "Request-URI" {
						err = message.SetRequestURI(target)
					} else {
						index, _, found := message.FindHeaderByType(sip.HeaderRoute, 0)
						if !found {
							return errors.New("publication lost its configured route")
						}
						err = message.ReplaceHeader(index, changedRoute)
					}
					edited.Store(err == nil)
					return err
				}
				if hook {
					_, err = f.endpoint.RegisterModule(sipforge.Module{
						Name: "change-publication-gruu", TransmitRequest: func(out *sipforge.SendContext) error { return edit(out.Message()) },
					})
				} else {
					err = edit(draft.Message())
				}
				if err != nil {
					t.Fatal(err)
				}
				requireRejectedPublicationWithoutWire(t, f, draft, hop, event.PublicationRefresh, hook)
				if !edited.Load() {
					t.Fatal("test did not add gr=other to the routed request")
				}
				if got := f.client.Info(); string(got.EntityTag) != "exact-route" {
					t.Fatalf("rejected route mutation damaged the valid publication: %+v", got)
				}
				requireQuietSubscribePeer(t, f.peer)
			})
		}
	}
}

func TestPublicationRejectsManagedHeaderViolationsBeforeWire(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*sip.Message) error
	}{
		{name: "missing Max-Forwards", edit: func(m *sip.Message) error {
			_, found, err := m.RemoveHeaderByType(sip.HeaderMaxForwards, 0)
			if err == nil && !found {
				return errors.New("test draft does not contain Max-Forwards")
			}
			return err
		}},
		{name: "duplicate Max-Forwards", edit: func(m *sip.Message) error {
			row, _, err := sip.ParseHeaderValue([]byte("Max-Forwards"), []byte("9"))
			if err != nil {
				return err
			}
			return m.AppendHeader(row)
		}},
		{name: "outbound SIP-ETag", edit: func(m *sip.Message) error {
			row, err := sip.NewGenericHeader([]byte("SIP-ETag"), []byte("response-only"))
			if err != nil {
				return err
			}
			return m.AppendHeader(row)
		}},
	} {
		for _, hook := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/TransmitRequest=%t", tc.name, hook), func(t *testing.T) {
				f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
				draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
				var changed atomic.Bool
				edit := func(message *sip.Message) error {
					err := tc.edit(message)
					changed.Store(err == nil)
					return err
				}
				var err error
				if hook {
					_, err = f.endpoint.RegisterModule(sipforge.Module{
						Name: "change-publication-managed-header",
						TransmitRequest: func(out *sipforge.SendContext) error {
							return edit(out.Message())
						},
					})
				} else {
					err = edit(draft.Message())
				}
				if err != nil {
					t.Fatal(err)
				}
				requireRejectedPublicationWithoutWire(t, f, draft, f.peer, event.PublicationInitial, hook)
				if !changed.Load() {
					t.Fatal("test did not modify the managed header")
				}
			})
		}
	}
}

func TestPublicationAcceptsConfiguredNumericMaxForwards(t *testing.T) {
	for _, number := range []uint32{0, 1, 73, 255} {
		t.Run(fmt.Sprint(number), func(t *testing.T) {
			f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
			draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
			index, _, found := draft.Message().FindHeaderByType(sip.HeaderMaxForwards, 0)
			if !found {
				t.Fatal("no generated Max-Forwards")
			}
			field, _, err := sip.ParseHeaderValue([]byte("Max-Forwards"), fmt.Appendf(nil, "%d", number))
			if err != nil {
				t.Fatal(err)
			}
			if err := draft.Message().ReplaceHeader(index, field); err != nil {
				t.Fatal(err)
			}
			wire := f.send(t, draft)
			if got := publicationHeaderValues(wire, "Max-Forwards"); len(got) != 1 || got[0] != fmt.Sprint(number) {
				t.Fatalf("wire Max-Forwards = %q, want %d", got, number)
			}
			f.grant(t, event.PublicationInitial, wire, "hop-count", 60)
		})
	}
}

func TestPublicationPausedOverrideTransportDoesNotAffectOtherUDP(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
	other, err := f.endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	if err := f.client.SetViaSentBy(f.transport, sipforge.PublishedAddress{Host: "paused.example.test", Port: 5090}); err != nil {
		t.Fatal(err)
	}
	if err := f.transport.PauseUDP(sipforge.UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	if err := f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{Transport: other}); err != nil {
		t.Fatal(err)
	}
	_, request := readPublication(t, f.peer, other)
	want := other.PublishedAddr()
	via := publicationVia(t, request)
	port, present := via.SentByPort()
	if string(via.SentByHost()) != want.Host || !present || port != want.Port {
		t.Fatalf("live transport Via = %s:%d present=%t, want %+v", via.SentByHost(), port, present, want)
	}
	replyPublication(t, f.peer, other, request, 200, "Published", "SIP-ETag: live-transport\r\nExpires: 60\r\n")
	f.complete(t, event.PublicationInitial, 200)
}

func TestPublicationPreservesNativeStrictRouteProjection(t *testing.T) {
	hop, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer hop.Close()
	strict := fmt.Sprintf("sip:strict@%s", hop.LocalAddr())
	const tail = "<sip:tail@127.0.0.1:5061;lr>"
	var routes []sip.Header
	for _, text := range []string{"<" + strict + ">", tail} {
		row, _, err := sip.ParseHeaderValue([]byte("Route"), []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		routes = append(routes, row)
	}
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Routes: routes})
	for _, tc := range []struct {
		operation event.PublicationOperation
		content   string
		tag       string
	}{
		{operation: event.PublicationInitial, content: "<presence/>"},
		{operation: event.PublicationRefresh, tag: "strict-one"},
	} {
		draft := preparePublication(t, f.client, tc.operation, tc.content)
		if got, want := subscriberTarget(t, draft.Message().RequestURI()), fmt.Sprintf("sip:resource@%s", f.peer.LocalAddr()); got != want {
			t.Fatalf("logical publication resource = %q, want %q", got, want)
		}
		if err := f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{Transport: f.transport}); err != nil {
			t.Fatal(err)
		}
		_, wire := readPublication(t, hop, f.transport)
		if got := subscriberTarget(t, wire.RequestURI()); got != strict {
			t.Fatalf("strict next hop = %q, want %q", got, strict)
		}
		want := fmt.Sprintf("%s,<sip:resource@%s>", tail, f.peer.LocalAddr())
		if got := strings.ReplaceAll(strings.Join(publicationHeaderValues(wire, "Route"), ","), ", ", ","); got != want {
			t.Fatalf("strict wire routes = %q, want %q", got, want)
		}
		checkPublicationCondition(t, wire, tc.tag)
		replyPublication(t, hop, f.transport, wire, 200, "Published", "SIP-ETag: strict-one\r\nExpires: 60\r\n")
		f.complete(t, tc.operation, 200)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationRejectsHiddenRouteBeforeSelectingNextHop(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
	unexpectedHop, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer unexpectedHop.Close()
	draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	original, err := draft.Message().RequestRoutingWire()
	if err != nil {
		t.Fatal(err)
	}
	route, _, err := sip.ParseHeaderValue([]byte("Route"),
		fmt.Appendf(nil, "<sip:unexpected@%s;lr;hide>", unexpectedHop.LocalAddr()))
	if err != nil {
		t.Fatal(err)
	}
	if err := draft.Message().AppendHeader(route); err != nil {
		t.Fatal(err)
	}
	if err := draft.Message().HideFirstRoute(); err != nil {
		t.Fatal(err)
	}
	visible, err := draft.Message().RequestRoutingWire()
	if err != nil || !bytes.Equal(visible, original) {
		t.Fatalf("fixture Route was not hidden from wire projection: visible=%q original=%q err=%v", visible, original, err)
	}
	err = f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{
		Transport: f.transport, EnableHiddenRoutes: true,
	})
	if !errors.Is(err, event.ErrInvalidPublication) || draft.Message() == nil || f.client.Info().Busy {
		t.Fatalf("hidden route rejection error=%v live draft=%t info=%+v", err, draft.Message() != nil, f.client.Info())
	}
	requireQuietSubscribePeer(t, unexpectedHop)
	requireQuietSubscribePeer(t, f.peer)
	select {
	case unexpected := <-f.completed:
		t.Fatalf("invalid hidden route delivered a completion: %+v", unexpected)
	default:
	}
}

func TestPublicationRejectsReplacementOfGeneratedCSeq(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
	draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	index, original, found := draft.Message().FindHeaderByType(sip.HeaderCSeq, 0)
	number, method, valid := original.CSeq()
	if !found || !valid || number == 0 || string(method.Token()) != "PUBLISH" {
		t.Fatalf("no generated PUBLISH CSeq: header=%q", original.Value())
	}
	replacement, _, err := sip.ParseHeaderValue([]byte("CSeq"), fmt.Appendf(nil, "%d PUBLISH", number+1))
	if err != nil {
		t.Fatal(err)
	}
	if err := draft.Message().ReplaceHeader(index, replacement); err != nil {
		t.Fatal(err)
	}
	requireRejectedPublicationWithoutWire(t, f, draft, f.peer, event.PublicationInitial, false)
}

type publicationReentrantContext struct {
	context.Context
	onDone func()
}

func (ctx publicationReentrantContext) Done() <-chan struct{} {
	ctx.onDone()
	return ctx.Context.Done()
}

func TestPublicationCanInspectClientFromCallerContextDone(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	var inspected, blocked atomic.Bool
	ctx := publicationReentrantContext{Context: context.Background(), onDone: func() {
		// Wait for Info from inside Done. Bound the wait so a regression
		// reports a failure and still lets the endpoint clean up.
		done := make(chan struct{})
		go func() {
			f.client.Info()
			inspected.Store(true)
			close(done)
		}()
		deadline := time.NewTimer(eventPeerWait / 2)
		defer deadline.Stop()
		select {
		case <-done:
		case <-deadline.C:
			blocked.Store(true)
		}
	}}
	sent := make(chan error, 1)
	go func() {
		sent <- f.client.SendPublish(ctx, draft, event.PublicationSendOptions{Transport: f.transport})
	}()
	if err := waitEventValue(t, sent); err != nil {
		t.Fatal(err)
	}
	if blocked.Load() || !inspected.Load() {
		t.Fatalf("caller Done could not inspect publication: inspected=%t blocked=%t", inspected.Load(), blocked.Load())
	}
	_, request := readPublication(t, f.peer, f.transport)
	f.grant(t, event.PublicationInitial, request, "reentrant-done", 60)
	if got := f.client.Info(); !got.HasGrant || got.Busy || string(got.EntityTag) != "reentrant-done" {
		t.Fatalf("publication did not finish normally after caller context reentrancy: %+v", got)
	}
}

func TestPublicationConfiguredHiddenRouteSelectsHopAndRestoresAfterLocalRejection(t *testing.T) {
	hop, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer hop.Close()
	value := fmt.Sprintf("<sip:hidden@%s;lr;hide>", hop.LocalAddr())
	route, _, err := sip.ParseHeaderValue([]byte("Route"), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Routes: []sip.Header{route}})
	foreignEndpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	foreign, err := foreignEndpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Release()

	initial := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	unprepared, err := initial.Message().RequestRoutingWire()
	if err != nil {
		t.Fatal(err)
	}
	err = f.client.SendPublish(t.Context(), initial, event.PublicationSendOptions{
		Transport: foreign, EnableHiddenRoutes: true,
	})
	if !errors.Is(err, sipforge.ErrUnsuitableTransport) || initial.Message() == nil || f.client.Info().Busy {
		t.Fatalf("foreign transport rejection error=%v live draft=%t info=%+v", err, initial.Message() != nil, f.client.Info())
	}
	if restored, err := initial.Message().RequestRoutingWire(); err != nil || !bytes.Equal(restored, unprepared) {
		t.Fatalf("locally rejected draft did not restore its visible Route: got=%q want=%q err=%v", restored, unprepared, err)
	}
	requireQuietSubscribePeer(t, hop)

	if err := f.client.SendPublish(t.Context(), initial, event.PublicationSendOptions{Transport: f.transport}); err != nil {
		t.Fatalf("retry with visible Route: %v", err)
	}
	_, visible := readPublication(t, hop, f.transport)
	if got := publicationHeaderValues(visible, "Route"); len(got) != 1 || got[0] != value {
		t.Fatalf("disabled hidden routes produced Route %q, want %q", got, value)
	}
	replyPublication(t, hop, f.transport, visible, 200, "Published", "Expires: 60\r\nSIP-ETag: visible-route\r\n")
	f.complete(t, event.PublicationInitial, 200)

	refresh := preparePublication(t, f.client, event.PublicationRefresh, "")
	if err := f.client.SendPublish(t.Context(), refresh, event.PublicationSendOptions{
		Transport: f.transport, EnableHiddenRoutes: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, hidden := readPublication(t, hop, f.transport)
	if got := publicationHeaderValues(hidden, "Route"); len(got) != 0 {
		t.Fatalf("enabled hidden routing exposed Route %q", got)
	}
	for _, request := range []*sip.Message{visible, hidden} {
		if got, want := subscriberTarget(t, request.RequestURI()), fmt.Sprintf("sip:resource@%s", f.peer.LocalAddr()); got != want {
			t.Fatalf("loose route changed logical resource: got %q want %q", got, want)
		}
	}
	checkPublicationCondition(t, hidden, "visible-route")
	replyPublication(t, hop, f.transport, hidden, 200, "Published", "Expires: 60\r\nSIP-ETag: hidden-route\r\n")
	f.complete(t, event.PublicationRefresh, 200)
	requireQuietSubscribePeer(t, f.peer)
}
