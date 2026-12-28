package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func replacesFixtureWire(method, sentBy, branch, headers string) []byte {
	return fmt.Appendf(nil, "%s sip:replacement@example.test SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP %s;branch=z9hG4bK-%s;rport\r\n"+
		"From: <sip:replacement-origin@example.test>;tag=replace-source\r\n"+
		"To: <sip:replacement@example.test>\r\n"+
		"Call-ID: %s@example.test\r\nCSeq: 37 %s\r\n"+
		"Max-Forwards: 70\r\nContact: <sip:replacement-origin@%s>\r\n"+
		"%sContent-Length: 0\r\n\r\n", method, sentBy, branch, branch, method, sentBy, headers)
}

func verifyReplacesFixture(t *testing.T, e *Endpoint, key DialogKey, early bool) ReplacesVerification {
	t.Helper()
	field := fmt.Sprintf("Replaces: %s;to-tag=%s;from-tag=%s", key.CallID, key.LocalTag, key.RemoteTag)
	if early {
		field += ";early-only"
	}
	in := transactionIndexReceived(t, e, replacesFixtureWire("INVITE", "127.0.0.1:5098", "verify-replaces", field+"\r\n"))
	defer in.Release()
	check, err := e.VerifyReplaces(in)
	if err != nil {
		t.Fatal(err)
	}
	return check
}

func requireReplacesStatus(t *testing.T, e *Endpoint, key DialogKey, early bool, want int) {
	t.Helper()
	check := verifyReplacesFixture(t, e, key, early)
	defer check.Release()
	if check.StatusCode != want || check.Dialog != nil {
		t.Fatalf("verification status = %d, match present = %t; want %d without a match", check.StatusCode, check.Dialog != nil, want)
	}
}

func createReplacesCallerDialog(t *testing.T, e *Endpoint, peer inviteClientTestPeer, code int) (*Dialog, dialogIdentityInvite) {
	t.Helper()
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText:   []byte("<sip:original-origin@example.test>"),
		RemoteText:  []byte("<sip:old-remote@example.test>"),
		ContactText: []byte("<sip:local-device@example.test>"),
	})
	initial := sendDialogIdentityInvite(t, d, peer)
	dialogIdentityReply{status: code, tag: "Mixed-Far-Tag", contact: "sip:old-remote@remote-device.example.test"}.send(t, peer, initial)
	wantState := TransactionProceeding
	if code == 200 {
		wantState = TransactionAccepted
	}
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key,
		TransactionReceive, TransactionCalling, wantState, code)
	return d, initial
}

func TestReplacesVerificationUsesScopedIdentityAndOwnsGuard(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	if e.HasCapability(sip.HeaderSupported, []byte("replaces")) {
		t.Fatal("fresh endpoint advertised Replaces without opt-in")
	}
	if err := e.EnableReplaces(); err != nil {
		t.Fatal(err)
	}
	if !e.HasCapability(sip.HeaderSupported, []byte("replaces")) {
		t.Fatal("enabled endpoint did not advertise Replaces")
	}
	peer := newInviteClientTestPeer(t, e, false)
	original, _ := createReplacesCallerDialog(t, e, peer, 200)
	info := original.Info()
	key := info.Key

	ordinary := transactionIndexReceived(t, e, replacesFixtureWire("INVITE", "127.0.0.1:5098", "ordinary-replaces", ""))
	defer ordinary.Release()
	check, err := e.VerifyReplaces(ordinary)
	if err != nil || check.StatusCode != 0 || check.Dialog != nil {
		check.Release()
		t.Fatalf("ordinary initial INVITE verification = %+v, %v", check, err)
	}

	folded := DialogKey{CallID: key.CallID, LocalTag: strings.ToLower(key.LocalTag), RemoteTag: strings.ToLower(key.RemoteTag)}
	wrongID := folded
	wrongID.CallID = strings.ToUpper(key.CallID)
	if wrongID.CallID == key.CallID {
		wrongID.CallID = strings.ToLower(key.CallID)
	}
	if wrongID.CallID == key.CallID {
		t.Fatalf("fixture Call-ID has no letters to change case: %q", key.CallID)
	}
	requireReplacesStatus(t, e, wrongID, false, 481)
	wrongOrientation := DialogKey{CallID: key.CallID, LocalTag: key.RemoteTag, RemoteTag: key.LocalTag}
	requireReplacesStatus(t, e, wrongOrientation, false, 481)
	requireReplacesStatus(t, e, folded, true, 486)

	// A second exact registry key can collide only in the Replaces lookup.
	// This fixture represents a non-INVITE dialog register with real live ownership.
	other := info
	other.Key = folded
	other.Local = preparationHeader(t, "From", []byte("<sip:other-local@example.test>;tag="+folded.LocalTag))
	other.Remote = preparationHeader(t, "To", []byte("<sip:other-remote@example.test>;tag="+folded.RemoteTag))
	e.mu.Lock()
	collision, err := e.registerDialogLocked(other, 0)
	e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer collision.Release()
		requireReplacesStatus(t, e, folded, false, 481)
		exact := e.FindDialog(key)
		if exact == nil {
			t.Fatal("extension lookup changed exact dispatch")
		}
		exact.Release()
	}()
	other.Key = DialogKey{CallID: "Subscribe-Only@fixture.example.test", LocalTag: "near", RemoteTag: "far"}
	other.Local = preparationHeader(t, "From", []byte("<sip:subscription-local@example.test>;tag=near"))
	other.Remote = preparationHeader(t, "To", []byte("<sip:subscription-remote@example.test>;tag=far"))
	e.mu.Lock()
	nonInvite, err := e.registerDialogLocked(other, 0)
	e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer nonInvite.Release()
	requireReplacesStatus(t, e, other.Key, false, 481)

	match := verifyReplacesFixture(t, e, folded, false)
	defer match.Release()
	if match.Dialog == nil || match.StatusCode != 0 {
		t.Fatalf("folded Replaces verification did not match: %+v", match)
	}
	original.Release()
	if got := match.Dialog.Info(); got.Key != key || got.State != DialogConfirmed {
		t.Fatalf("guard lost its independent reference to the original dialog: %+v", got)
	}
	outbound, err := match.Dialog.ReplacesHeader(false)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := outbound.Replaces()
	if !ok || string(value.CallID) != key.CallID || string(value.ToTag) != key.RemoteTag || string(value.FromTag) != key.LocalTag {
		t.Fatalf("outgoing Replaces is not in recipient orientation: %+v", value)
	}
	e.mu.Lock()
	match.Dialog.record.terminateLocked()
	e.mu.Unlock()
	requireReplacesStatus(t, e, folded, false, 603)
	if got := match.Dialog.Info().State; got != DialogTerminated {
		t.Fatalf("existing guard could not read retained terminated state: %v", got)
	}
}

func TestReplacesEarlyDialogEligibilityUsesOriginalInitiator(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	t.Cleanup(func() { _ = e.Close() })
	uacPeer := newInviteClientTestPeer(t, e, false)
	uac, _ := createReplacesCallerDialog(t, e, uacPeer, 183)
	if got := uac.Info().State; got != DialogEarly {
		t.Fatalf("outgoing originating call did not establish an early branch: %v", got)
	}
	for _, early := range []bool{false, true} {
		check := verifyReplacesFixture(t, e, uac.Info().Key, early)
		if check.StatusCode != 0 || check.Dialog == nil || check.Dialog.Info().Key != uac.Info().Key {
			check.Release()
			t.Fatalf("inbound replacement of an early locally originated call = %+v", check)
		}
		check.Release()
		if _, err := uac.ReplacesHeader(early); err == nil {
			t.Fatal("outgoing replacement allowed when the remote peer did not originate the early call")
		}
	}

	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	remote := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	writeEndpointUDPTest(t, remote, transport.LocalAddr(), replacesFixtureWire("INVITE", udpEndpointTestAddr(remote).String(), "early-replaces", ""))
	in := inviteServerTransportReceive(t, requests)
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, nil)
	uas, err := e.NewServerDialog(in, tx, ServerDialogOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer uas.Release()
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	out, err := uas.PrepareInviteResponse(in, 183, "")
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := tx.SendInviteResponse(t.Context(), out)
	if err != nil {
		out.Release()
	}
	if err != nil || pending || result.Err != nil {
		t.Fatalf("send early response: %+v, %t, %v", result, pending, err)
	}
	requireInviteCancelResponse(t, readInviteServerTransportUDP(t, remote, transport), 183, sip.MethodInvite, 37)
	if got := uas.Info().State; got != DialogEarly {
		t.Fatalf("native UAS did not establish early dialog: %v", got)
	}
	for _, early := range []bool{false, true} {
		requireReplacesStatus(t, e, uas.Info().Key, early, 481)
		row, err := uas.ReplacesHeader(early)
		if err != nil {
			t.Fatal(err)
		}
		value, ok := row.Replaces()
		if !ok || value.EarlyOnly != early || string(value.ToTag) != uas.Info().Key.RemoteTag || string(value.FromTag) != uas.Info().Key.LocalTag {
			t.Fatalf("early outgoing field = %+v", value)
		}
	}
}

func TestReplacesEnabledEndpointRejectsInvalidCombinationsOnWire(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	if err := e.EnableReplaces(); err != nil {
		t.Fatal(err)
	}
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const field = "Replaces: Original-ID@example.test;to-tag=Near;from-tag=Far\r\n"
	for _, test := range []struct {
		name, method, fields string
	}{
		{"duplicate-replaces", "INVITE", field + "rEpLaCeS: Other@example.test;to-tag=X;from-tag=Y\r\n"},
		{"contradictory-join", "INVITE", field + "Join: Original-ID@example.test;to-tag=Near;from-tag=Far\r\n"},
		{"wrong-method", "OPTIONS", field},
		{"missing-required-tag", "INVITE", "Replaces: Original-ID@example.test;to-tag=Near\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := replacesFixtureWire(test.method, udpEndpointTestAddr(peer).String(), test.name, test.fields)
			writeEndpointUDPTest(t, peer, transport.LocalAddr(), wire)
			got := readInviteServerTransportUDP(t, peer, transport)
			msg, err := sip.Parse(got)
			if err != nil {
				t.Fatal(err)
			}
			if msg.StatusCode() == 100 {
				got = readInviteServerTransportUDP(t, peer, transport)
			}
			method, err := sip.NewMethod([]byte(test.method))
			if err != nil {
				t.Fatal(err)
			}
			requireInviteCancelResponse(t, got, 400, method.Kind(), 37)
		})
	}
}

func TestReplacesMalformedAckAndCancelCannotAffectOriginalInvite(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	if err := e.EnableReplaces(); err != nil {
		t.Fatal(err)
	}
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	sentBy := udpEndpointTestAddr(peer).String()
	const branch = "replaces-original"
	const field = "Replaces: Other@example.test;to-tag=Near;from-tag=Far\r\n"
	writeEndpointUDPTest(t, peer, transport.LocalAddr(), replacesFixtureWire("INVITE", sentBy, branch, ""))
	in := inviteServerTransportReceive(t, requests)
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, nil)
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	provisional, err := e.NewResponse(in, 183, "")
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := tx.SendInviteResponse(t.Context(), provisional)
	if err != nil {
		provisional.Release()
	}
	if err != nil || pending || result.Err != nil {
		t.Fatalf("send original provisional response: %+v, %t, %v", result, pending, err)
	}
	requireInviteCancelResponse(t, readInviteServerTransportUDP(t, peer, transport), 183, sip.MethodInvite, 37)

	writeEndpointUDPTest(t, peer, transport.LocalAddr(), replacesFixtureWire("ACK", sentBy, branch, field))
	inviteServerTransportUDPBarrier(t, peer, transport, requests)
	requireEndpointUDPQuiet(t, peer)
	writeEndpointUDPTest(t, peer, transport.LocalAddr(), replacesFixtureWire("CANCEL", sentBy, branch, field))
	requireInviteCancelResponse(t, readInviteServerTransportUDP(t, peer, transport), 400, sip.MethodCancel, 37)
	inviteServerTransportUDPBarrier(t, peer, transport, requests)
	requireEndpointUDPQuiet(t, peer)
	if info := tx.Info(); info.State != TransactionProceeding || info.StatusCode != 183 {
		t.Fatalf("malformed Replaces control requests affected original INVITE: %+v", info)
	}
}

func TestReplacesApplicationAuthorizesAndWritesBeforeClosingOriginal(t *testing.T) {
	for _, test := range []struct {
		name         string
		originalCode int
		denied       bool
		writeVeto    bool
	}{
		{name: "policy-declined", originalCode: 200, denied: true},
		{name: "acceptance-failed", originalCode: 200, writeVeto: true},
		{name: "confirmed-bye", originalCode: 200},
		{name: "early-cancel", originalCode: 183},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, requests := newInviteServerTransportFixture(t)
			if err := e.EnableReplaces(); err != nil {
				t.Fatal(err)
			}
			peer := newInviteClientTestPeer(t, e, false)
			original, initial := createReplacesCallerDialog(t, e, peer, test.originalCode)
			before := original.Info()
			if before.State == DialogConfirmed {
				ack, err := original.PrepareSuccessACK(initial.tx)
				if err != nil {
					t.Fatal(err)
				}
				result, pending, err := original.SendSuccessACK(t.Context(), ack, peer.transport, peer.address, nil)
				if err != nil {
					ack.Release()
				}
				if err != nil || pending || result.Err != nil {
					t.Fatalf("complete original INVITE ACK: %+v, %t, %v", result, pending, err)
				}
				if got := parseInviteACKFixture(t, peer.read()).Method().Kind(); got != sip.MethodAck {
					t.Fatalf("got original request %v before replacement; want ACK", got)
				}
			}

			replacer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			row := fmt.Sprintf("Replaces: %s;to-tag=%s;from-tag=%s\r\n", before.Key.CallID, before.Key.LocalTag, before.Key.RemoteTag)
			wire := replacesFixtureWire("INVITE", udpEndpointTestAddr(replacer).String(), "authorized-replaces", row)
			writeEndpointUDPTest(t, replacer, peer.transport.LocalAddr(), wire)
			in := inviteServerTransportReceive(t, requests)
			check, err := e.VerifyReplaces(in)
			defer check.Release()
			if err != nil || check.StatusCode != 0 || check.Dialog == nil || check.Dialog.Info().Key != before.Key {
				t.Fatalf("verify eligible replacement = %+v, %v", check, err)
			}
			requireEndpointUDPQuiet(t, replacer)
			peer.requireQuiet()
			if check.Dialog.Info().State != before.State {
				t.Fatal("verification changed the original dialog before application action")
			}

			tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, nil)
			reject := func(status int) {
				t.Helper()
				response, err := e.NewResponse(in, status, "")
				if err != nil {
					t.Fatal(err)
				}
				result, pending, err := tx.SendInviteResponse(t.Context(), response)
				if err != nil {
					response.Release()
				}
				if err != nil || pending || result.Err != nil {
					t.Fatalf("send application rejection: %+v, %t, %v", result, pending, err)
				}
				requireInviteCancelResponse(t, readInviteServerTransportUDP(t, replacer, peer.transport), status, sip.MethodInvite, 37)
				peer.requireQuiet()
				if check.Dialog.Info().State != before.State {
					t.Fatal("rejection changed the original dialog")
				}
			}
			if test.denied {
				if err := tx.FeedRequest(in); err != nil {
					t.Fatal(err)
				}
				reject(403)
				return
			}

			accepted, err := e.NewServerDialog(in, tx, ServerDialogOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer accepted.Release()
			if err := tx.FeedRequest(in); err != nil {
				t.Fatal(err)
			}
			out, err := accepted.PrepareInviteResponse(in, 200, "")
			if err != nil {
				t.Fatal(err)
			}
			veto := errors.New("test replacement acceptance failure")
			if test.writeVeto {
				registerEndpointDispatchTest(t, e, Module{
					Name: "replacement-acceptance-failure",
					TransmitResponse: func(response *SendContext) error {
						if response.Message().StatusCode() == 200 {
							return veto
						}
						return nil
					},
				})
			}
			written := make(chan time.Time, 1)
			result, pending, err := tx.SendInviteResponseWithReplayAndWriteConfirmation(t.Context(), out,
				func(replay *InviteReplay, _ time.Time, _ TransactionTimers) { replay.Release() },
				func(at time.Time) { written <- at },
			)
			if err != nil {
				out.Release()
			}
			if test.writeVeto {
				if !errors.Is(err, veto) || pending || result != (TransportSendResult{}) {
					t.Fatalf("reject local 2xx write: %+v, %t, %v", result, pending, err)
				}
				select {
				case at := <-written:
					t.Fatalf("locally failed acceptance confirmed its write at %v", at)
				default:
				}
				reject(488)
				return
			}
			if err != nil || pending || result.Err != nil {
				t.Fatalf("accept replacement: %+v, %t, %v", result, pending, err)
			}
			if at := endpointAwait(t, written); at.IsZero() {
				t.Fatal("successful replacement write carried no timestamp")
			}
			requireInviteCancelResponse(t, readInviteServerTransportUDP(t, replacer, peer.transport), 200, sip.MethodInvite, 37)
			peer.requireQuiet()

			var end *Transaction
			wantMethod := sip.MethodBye
			byeEvents := make(chan transactionIndexEvent, 16)
			if before.State == DialogConfirmed {
				method := preparationMethod(t, []byte("BYE"))
				bye, err := check.Dialog.PrepareRequest(method, DialogRequestOptions{})
				if err != nil {
					t.Fatal(err)
				}
				end, err = check.Dialog.SendRequest(t.Context(), bye, DialogSendOptions{Transport: peer.transport, Peer: peer.address}, transactionIndexOwner(byeEvents))
				if err != nil {
					bye.Release()
					t.Fatal(err)
				}
			} else {
				wantMethod = sip.MethodCancel
				cancel, err := initial.tx.PrepareCancel()
				if err != nil {
					t.Fatal(err)
				}
				end, err = initial.tx.StartCancel(t.Context(), cancel, TransactionClientOptions{}, nil)
				if err != nil {
					cancel.Release()
					t.Fatal(err)
				}
			}
			defer end.Release()
			originalEnd := parseInviteACKFixture(t, peer.read())
			callID, _ := preparedHeader(t, originalEnd, sip.HeaderCallID).CallID()
			if originalEnd.Method().Kind() != wantMethod || string(callID) != before.Key.CallID {
				t.Fatalf("original call teardown method=%s Call-ID=%q, want method kind %v for original dialog", originalEnd.Method().Token(), callID, wantMethod)
			}
			if wantMethod == sip.MethodBye {
				reply := fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d BYE\r\nContent-Length: 0\r\n\r\n",
					preparedHeader(t, originalEnd, sip.HeaderVia).Value(), preparedHeader(t, originalEnd, sip.HeaderFrom).Value(),
					preparedHeader(t, originalEnd, sip.HeaderTo).Value(), callID, preparedCSeq(t, originalEnd))
				requireTransactionIndexEvent(t, endpointAwait(t, byeEvents), end.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
				peer.write(reply)
				requireTransactionIndexEvent(t, endpointAwait(t, byeEvents), end.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
				requireReplacesStatus(t, e, before.Key, false, 603)
				for _, retired := range []*Transaction{end, initial.tx} {
					if err := retired.Terminate(0); err != nil {
						t.Fatal(err)
					}
				}
				original.Release()
				check.Release()
				requireReplacesStatus(t, e, before.Key, false, 481)
			}
		})
	}
}

func attendedReplacesFixtureURI(host, method string) []byte {
	const query = "?Replaces=Replace%2DCall%40Example.TEST%3Bto-tag%3DReceiver%3Bfrom-tag%3DInitiator&Require=replaces&X-Ignore=uri-secret-canary"
	return []byte("sip:replacement@" + host + ";transport=udp;method=" + method + ";x-use=1" + query)
}

func requireAttendedReplacesDraft(t *testing.T, message *sip.Message) {
	t.Helper()
	raw, err := message.RequestTargetText()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.ContainsAny(raw, "?") || bytes.Contains(raw, []byte(";method=")) ||
		!bytes.Contains(raw, []byte(";transport=udp")) || !bytes.Contains(raw, []byte(";x-use=1")) {
		t.Fatalf("replacement target did not strip only method and query: %q", raw)
	}
	if target := message.RequestURI(); target != nil {
		if address, ok := target.AsSIPURI(); ok {
			parts := address.Components()
			if len(parts.Headers) != 0 {
				t.Fatal("prepared Request-URI retained URI headers in its representation")
			}
		}
	}
	var replacements, required int
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		switch strings.ToLower(string(row.WireName())) {
		case "replaces":
			replacements++
			got, ok := row.Replaces()
			if !ok || string(got.CallID) != "Replace-Call@Example.TEST" || string(got.ToTag) != "Receiver" || string(got.FromTag) != "Initiator" {
				t.Fatalf("Replaces URI header not decoded exactly once: %+v", got)
			}
		case "require":
			required++
			if string(row.Value()) != "replaces" {
				t.Fatalf("require = %q", row.Value())
			}
		case "x-ignore":
			t.Fatal("unapproved URI header was projected to the SIP message")
		}
	}
	if replacements != 1 || required != 1 {
		t.Fatalf("Replaces and Require field counts = %d, %d", replacements, required)
	}
}

func TestReplacesAttendedURIMapsThroughBothInitialInviteBuilders(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	if err := e.EnableReplaces(); err != nil {
		t.Fatal(err)
	}
	method, err := sip.NewMethod([]byte("INVITE"))
	if err != nil {
		t.Fatal(err)
	}
	target := attendedReplacesFixtureURI("receiver.example.test", "INVITE")
	out, err := e.NewRequest(RequestSpec{
		Method: method, TargetText: target,
		FromText: []byte("<sip:sender@example.test>"), ToText: []byte("<sip:replacement@receiver.example.test>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	requireAttendedReplacesDraft(t, out.Message())
	d, err := e.NewClientDialog(ClientDialogOptions{
		LocalText: []byte("<sip:sender@example.test>"), RemoteText: fmt.Appendf(nil, "<%s>", target),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release()
	draft, err := d.PrepareInvite()
	if err != nil {
		t.Fatal(err)
	}
	defer draft.Release()
	requireAttendedReplacesDraft(t, draft.Message())
	if uri := d.Info().Target; uri == nil {
		t.Fatal("dialog lost original target")
	} else if u, _ := uri.AsSIPURI(); len(u.Components().Headers) != 3 {
		t.Fatal("preparation edited the retained source URI")
	}
	bad, err := e.NewRequest(RequestSpec{
		Method: method, TargetText: attendedReplacesFixtureURI("receiver.example.test", "OPTIONS"),
		FromText: []byte("<sip:sender@example.test>"), ToText: []byte("<sip:replacement@receiver.example.test>"),
	})
	if bad != nil {
		bad.Release()
	}
	if bad != nil || err == nil {
		t.Fatal("accepted URI whose method conflicts with an initial INVITE")
	}
}

func TestReplacesURIProjectionUsesASCIIHeaderNamesAndInitialInviteOnly(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	method := preparationMethod(t, []byte("INVITE"))
	target := attendedReplacesFixtureURI(peer.address.String(), "INVITE")
	const lookalikes = "&Replace%C5%BF=not-a-valid-replacement&Requ%EF%BD%89re=not-a-supported-extension"
	lookalikeTarget := append(bytes.Clone(target), lookalikes...)
	initial, err := e.NewRequest(RequestSpec{
		Method: method, TargetText: lookalikeTarget,
		FromText: []byte("<sip:sender@example.test>"), ToText: []byte("<sip:replacement@example.test>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer initial.Release()
	requireAttendedReplacesDraft(t, initial.Message())
	for i := range initial.Message().HeaderCount() {
		row, _ := initial.Message().HeaderAt(i)
		if bytes.Contains(row.Value(), []byte("not-a-")) {
			t.Fatalf("lookalike URI field was projected onto the message: %s", row.WireName())
		}
	}

	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText:   []byte("<sip:original-origin@example.test>"),
		RemoteText:  []byte("<sip:old-remote@example.test>"),
		ContactText: []byte("<sip:local-device@example.test>"),
	})
	call := sendDialogIdentityInvite(t, d, peer)
	dialogIdentityReply{status: 200, tag: "Old-Remote-Tag", contact: string(target)}.send(t, peer, call)
	requireTransactionIndexEvent(t, endpointAwait(t, call.events), call.tx.Info().Key,
		TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	ack, err := d.PrepareSuccessACK(call.tx)
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := d.SendSuccessACK(t.Context(), ack, peer.transport, peer.address, nil)
	if err != nil {
		ack.Release()
	}
	if err != nil || pending || result.Err != nil {
		t.Fatalf("send original ACK: %+v, %t, %v", result, pending, err)
	}
	if got := parseInviteACKFixture(t, peer.read()).Method().Kind(); got != sip.MethodAck {
		t.Fatalf("got original request %v; want ACK", got)
	}
	remote, ok := d.Info().Target.AsSIPURI()
	if !ok || len(remote.Components().Headers) != 3 {
		t.Fatal("original Contact fixture lost its URI query before re-INVITE")
	}
	ordinary, err := d.PrepareRequest(method, DialogRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if ordinary.Message() != nil {
			ordinary.Release()
		}
	})
	end, err := d.SendRequest(t.Context(), ordinary, DialogSendOptions{Transport: peer.transport, Peer: peer.address}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer end.Release()
	wire := parseInviteACKFixture(t, peer.read())
	if wire.Method().Kind() != sip.MethodInvite || preparedTag(t, wire, sip.HeaderTo) != "Old-Remote-Tag" {
		t.Fatal("ordinary re-INVITE lost its original dialog identity")
	}
	for _, name := range []string{"Replaces", "Require"} {
		if got := inviteACKValues(wire, name); len(got) != 0 {
			t.Fatalf("ordinary re-INVITE projected %s: %q", name, got)
		}
	}
	if text, err := wire.RequestTargetText(); err != nil || bytes.Contains(text, []byte("?")) {
		t.Fatalf("ordinary re-INVITE request target = %q, %v", text, err)
	}
}

func TestReplacesURIWithholdsKnownEarlyDialogFromWrongRecipient(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	if err := e.EnableReplaces(); err != nil {
		t.Fatal(err)
	}
	oldPeer := newInviteClientTestPeer(t, e, false)
	original, _ := createReplacesCallerDialog(t, e, oldPeer, 183)
	key := original.Info().Key
	value := fmt.Sprintf("%s;to-tag=%s;from-tag=%s;early-only", key.CallID, key.RemoteTag, key.LocalTag)
	uri := []byte("sip:replacement@" + oldPeer.address.String() + ";transport=udp?Replaces=" + url.QueryEscape(value) + "&Require=replaces")
	out, err := e.NewRequest(RequestSpec{
		Method:      preparationMethod(t, []byte("INVITE")),
		TargetText:  uri,
		FromText:    []byte("<sip:sender@example.test>"),
		ToText:      []byte("<sip:replacement@example.test>"),
		ContactText: []byte("<sip:sender@local-device.example.test>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{Transport: oldPeer.transport}, nil)
	if err != nil || pending || !errors.Is(result.Err, ErrInvalidReplacementRequest) || result.Count != 0 {
		t.Fatalf("early replacement addressed to original recipient = %+v, %t, %v", result, pending, err)
	}
	oldPeer.requireQuiet()
	if got := original.Info().State; got != DialogEarly {
		t.Fatalf("inadmissible outgoing replacement modified original dialog: %v", got)
	}
}

func TestReplacesSendValidatesRequireAfterTransmitEdits(t *testing.T) {
	e, logs := newLoggingIntegrationEndpoint(t, "replaces-guard")
	if err := e.EnableReplaces(); err != nil {
		t.Fatal(err)
	}
	peer := newInviteClientTestPeer(t, e, false)
	const canary = "unapproved-replaces-extension-canary"
	attempt := make(chan struct{}, 1)
	registerEndpointDispatchTest(t, e, Module{
		Name: "replaces-after-prepare",
		TransmitRequest: func(out *SendContext) error {
			row, err := sip.NewGenericHeader([]byte("Require"), []byte(canary))
			if err == nil {
				err = out.Message().AppendHeader(row)
			}
			attempt <- struct{}{}
			return err
		},
	})
	d, err := e.NewClientDialog(ClientDialogOptions{
		LocalText:  []byte("<sip:sender@example.test>"),
		RemoteText: fmt.Appendf(nil, "<%s>", attendedReplacesFixtureURI(peer.address.String(), "INVITE")),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release()
	draft, err := d.PrepareInvite()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if draft.Message() != nil {
			draft.Release()
		}
	})
	tx, err := d.NewInviteTransaction(draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Release()
	trace := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingChildSpanID, TraceFlags: "01", Valid: true}
	ctx := context.WithValue(t.Context(), loggingTestTraceKey{}, trace)
	result, pending, err := tx.SendInvite(ctx, draft, peer.transport, peer.address, InviteClientOptions{})
	endpointAwait(t, attempt)
	if !errors.Is(err, ErrUnsupportedRequestExtension) || pending || result != (TransportSendResult{}) || draft.Message() == nil {
		t.Fatalf("unsupported final Require admission = %+v, %t, %v; draft still owned = %t", result, pending, err, draft.Message() != nil)
	}
	peer.requireQuiet()
	rejected := logs.await(t, "replacement send refusal", func(record loggingTestRecord) bool {
		return loggingOperation("transfer", "send")(record) && record.message == "SIP replacement request rejected"
	})
	if rejected.level != LogDebug || rejected.text("error") != "unsupported_extension" {
		t.Fatalf("replacement send refusal = %+v", rejected)
	}
	requireLoggingTrace(t, rejected, trace)
	requireLogExcludesCanaries(t, logs.snapshot(), canary, "uri-secret-canary", "Replace-Call@Example.TEST", "Receiver", "Initiator")
}

func TestReplacesIndependentInviteWithholdsUnsupportedRequire(t *testing.T) {
	for _, test := range []struct {
		name, component, operation, report string
	}{
		{"stateless", "stateless", "complete", "stateless send failed"},
		{"direct", "transport", "send", "transport send rejected"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, logs := newLoggingIntegrationEndpoint(t, "independent-replaces-guard")
			if err := e.EnableReplaces(); err != nil {
				t.Fatal(err)
			}
			peer := newInviteClientTestPeer(t, e, false)
			const canary = "unavailable-independent-extension-canary"
			registerEndpointDispatchTest(t, e, Module{
				Name: "independent-replaces-transmit-edit",
				TransmitRequest: func(out *SendContext) error {
					row, err := sip.NewGenericHeader([]byte("Require"), []byte(canary))
					if err != nil {
						return err
					}
					return out.Message().AppendHeader(row)
				},
			})
			out, err := e.NewRequest(RequestSpec{
				Method:      preparationMethod(t, []byte("INVITE")),
				TargetText:  attendedReplacesFixtureURI(peer.address.String(), "INVITE"),
				FromText:    []byte("<sip:sender@example.test>"),
				ToText:      []byte("<sip:replacement@example.test>"),
				ContactText: []byte("<sip:sender@local-device.example.test>"),
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if out.Message() != nil {
					out.Release()
				}
			})
			trace := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingChildSpanID, TraceFlags: "01", Valid: true}
			ctx := context.WithValue(t.Context(), loggingTestTraceKey{}, trace)
			if test.name == "direct" {
				// Direct transport submission requires the caller to populate the top Via.
				via := preparationHeader(t, "Via", fmt.Appendf(nil, "SIP/2.0/UDP %s;branch=z9hG4bK-direct-replaces", peer.transport.LocalAddr()))
				if err := out.Message().ReplaceTopVia(via); err != nil {
					t.Fatal(err)
				}
				result, pending, err := peer.transport.Send(ctx, out, peer.address, nil)
				if !errors.Is(err, ErrUnsupportedRequestExtension) || pending || result != (TransportSendResult{}) || out.Message() == nil {
					t.Fatalf("direct admission = %+v, %t, %v; draft still owned = %t", result, pending, err, out.Message() != nil)
				}
			} else {
				completed := make(chan StatelessResult, 1)
				result, pending, err := e.SendRequest(ctx, out, StatelessOptions{Transport: peer.transport}, func(_ *SendContext, result StatelessResult) bool {
					completed <- result
					return false
				})
				if err != nil || pending || !errors.Is(result.Err, ErrUnsupportedRequestExtension) || result.Count != 0 || out.Message() != nil {
					t.Fatalf("stateless admission = %+v, %t, %v; draft still owned = %t", result, pending, err, out.Message() != nil)
				}
				if outcome := endpointAwait(t, completed); !errors.Is(outcome.Err, ErrUnsupportedRequestExtension) || outcome.Count != 0 {
					t.Fatalf("stateless completion = %+v", outcome)
				}
			}
			peer.requireQuiet()
			rejected := logs.await(t, "independent replacement send refusal", func(record loggingTestRecord) bool {
				return loggingOperation(test.component, test.operation)(record) && record.message == test.report
			})
			if rejected.level != LogDebug || rejected.text("error") != "unsupported_extension" {
				t.Fatalf("independent replacement send refusal = %+v", rejected)
			}
			requireLoggingTrace(t, rejected, trace)
			requireLogExcludesCanaries(t, logs.snapshot(), canary, "uri-secret-canary", "Replace-Call@Example.TEST", "Receiver", "Initiator")
		})
	}
}

func TestReplacesSupportedThirtyThirdRequireOptionSurvivesOnWire(t *testing.T) {
	for _, variant := range []struct {
		name string
		hook bool
	}{
		{name: "uri-projection"},
		{name: "transmit-edit", hook: true},
	} {
		t.Run(variant.name, func(t *testing.T) {
			testReplacesLongRequireWire(t, variant.hook)
		})
	}
}

func testReplacesLongRequireWire(t *testing.T, hook bool) {
	t.Helper()
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	if err := e.EnableReplaces(); err != nil {
		t.Fatal(err)
	}
	const tail = "supported-tail-option"
	if err := e.AddCapabilities(sip.HeaderSupported, []byte(tail)); err != nil {
		t.Fatal(err)
	}
	peer := newInviteClientTestPeer(t, e, false)
	target := attendedReplacesFixtureURI(peer.address.String(), "INVITE")
	if hook {
		target = bytes.Replace(target, []byte("&Require=replaces&"), []byte("&"), 1)
		registerEndpointDispatchTest(t, e, Module{
			Name: "long-require-transmit-edit",
			TransmitRequest: func(out *SendContext) error {
				row, err := sip.NewGenericHeader([]byte("Require"), []byte(strings.Repeat("replaces,", 32)+tail))
				if err != nil {
					return err
				}
				return out.Message().AppendHeader(row)
			},
		})
	} else {
		target = bytes.Replace(target, []byte("&Require=replaces&"), []byte("&Require="+strings.Repeat("replaces%2C", 32)+tail+"&"), 1)
	}
	out, err := e.NewRequest(RequestSpec{
		Method:      preparationMethod(t, []byte("INVITE")),
		TargetText:  target,
		FromText:    []byte("<sip:sender@example.test>"),
		ToText:      []byte("<sip:replacement@example.test>"),
		ContactText: []byte("<sip:sender@local-device.example.test>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{Transport: peer.transport}, nil)
	if err != nil || pending || result.Err != nil || result.Count == 0 {
		t.Fatalf("send with 33 supported requirement items: %+v, %t, %v", result, pending, err)
	}
	wire := peer.read()
	var got []string
	for line := range bytes.SplitSeq(wire, []byte("\r\n")) {
		name, value, found := bytes.Cut(line, []byte(":"))
		if found && bytes.EqualFold(name, []byte("Require")) {
			for item := range bytes.SplitSeq(value, []byte(",")) {
				got = append(got, string(bytes.TrimSpace(item)))
			}
		}
	}
	if joined := strings.Join(got, ","); joined != strings.Repeat("replaces,", 32)+tail {
		t.Fatalf("real INVITE Require options = %q; want all 33 in order", got)
	}
}
