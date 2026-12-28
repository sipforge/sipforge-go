package invite_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const recordingUpdateXML = `<?xml version="1.0" encoding="UTF-8"?><recording xmlns="urn:ietf:params:xml:ns:recording:1"/>`

const recordingUpdatePart = "Content-Type: application/rs-metadata+xml\r\nContent-Disposition: recording-session\r\n"

func openRecordingUpdateServer(t *testing.T, update invite.RecordingUpdateOptions, control func(*invite.Session, invite.UpdateEvent) invite.UpdateMode, configure func(*sipforge.Endpoint)) *updateTestPeer {
	t.Helper()
	return openRecordingUpdateServerRole(t, invite.RecordingSRS, update, control, configure)
}

func openRecordingUpdateServerRole(t *testing.T, role invite.RecordingRole, update invite.RecordingUpdateOptions, control func(*invite.Session, invite.UpdateEvent) invite.UpdateMode, configure func(*sipforge.Endpoint)) *updateTestPeer {
	t.Helper()
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 80 * time.Millisecond})
	if err := service.EnableUpdate(); err != nil {
		t.Fatal(err)
	}
	if configure != nil {
		configure(endpoint)
	}
	transport, peer := sessionUDP(t, endpoint)
	f := &updateTestPeer{
		transport: transport, peer: peer, role: sipforge.TransactionServer, states: make(chan invite.StateEvent, 8),
		localContact: "sip:recorder@" + transport.LocalAddr().String(), peerContact: "sip:source@" + sessionPeerAddress(peer).String(),
	}
	localMarker, peerMarker := "+sip.srs", "+sip.src"
	initialOffer := recordingAnswerOffer
	responseSDP := strings.Replace(recordingAnswerOffer, "sendonly", "recvonly", 1)
	ackAnswer := ""
	if role == invite.RecordingSRC {
		localMarker, peerMarker = peerMarker, localMarker
		initialOffer, responseSDP, ackAnswer = "", recordingAnswerOffer, responseSDP
	}
	received := make(chan sessionServerResult, 1)
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "recording-update-server-fixture",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodInvite {
				return false
			}
			session, err := service.NewServer(in, invite.ServerOptions{
				SessionOptions: invite.SessionOptions{
					RecordingRole: role, RecordingUpdates: update,
					OnState:  func(_ *invite.Session, event invite.StateEvent) { f.states <- event },
					OnUpdate: control,
				},
				Dialog: sipforge.ServerDialogOptions{ContactText: []byte("<" + f.localContact + ">;" + localMarker)},
			})
			received <- sessionServerResult{session, err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fields := "Require: siprec\r\n"
	if initialOffer != "" {
		fields += sdpField
	}
	initial := sessionWireInvite(f.localContact, f.peerContact, sessionPeerAddress(f.peer).String(), "UDP", fields, []byte(initialOffer))
	initial = bytes.Replace(initial, []byte("Contact: <"+f.peerContact+">"), []byte("Contact: <"+f.peerContact+">;"+peerMarker), 1)
	f.initial = parseDescriptionMessage(t, initial)
	f.remote = sessionHeader(f.initial, "From")
	f.send(t, initial)
	f.session = sessionServer(t, received)
	sessionSendResponse(t, f.session, invite.Null, 200, "", pionDescription(t, []byte(responseSDP)))
	_, response := f.readReply(t, 200, sessionHeader(f.initial, "CSeq"))
	f.local = sessionHeader(response, "To")
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackInitial(t, ackAnswer)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	return f
}

func recordingUpdateRequest(f *updateTestPeer, sequence int, fields string, body []byte) []byte {
	contact := "Contact: <" + f.peerContact + ">;+sip.src\r\n"
	wire := f.request(updateMethod, sequence, fmt.Sprintf("recording-update-%d", sequence), "", contact+fields, "")
	wire = bytes.Replace(wire, []byte("Content-Length: 0\r\n\r\n"), fmt.Appendf(nil, "Content-Length: %d\r\n\r\n", len(body)), 1)
	return append(wire, body...)
}

func TestRecordingMetadataOnlyUpdateNotifiesOnceBeforeWriteAndRetry(t *testing.T) {
	type observation struct {
		kind, xml, method string
		sequence          uint32
	}
	events := make(chan observation, 8)
	var veto atomic.Bool
	f := openRecordingUpdateServer(t, invite.RecordingUpdateOptions{
		Metadata: invite.RecordingMetadataCurrent,
		Verify: func(_ *invite.Session, event invite.RecordingMetadataEvent) (*sipforge.SendContext, error) {
			events <- observation{kind: "verify", xml: string(event.XML), method: string(event.Request.Message().Method().Token()), sequence: event.CSeq}
			return nil, nil
		},
		OnAccepted: func(_ *invite.Session, event invite.RecordingMetadataEvent) {
			events <- observation{kind: "notify", xml: string(event.XML), method: string(event.Request.Message().Method().Token()), sequence: event.CSeq}
		},
	}, nil, func(endpoint *sipforge.Endpoint) {
		_, err := endpoint.RegisterModule(sipforge.Module{
			Name: "recording-update-retry-first-response",
			TransmitResponse: func(out *sipforge.SendContext) error {
				if out.Message().StatusCode() == 200 && sessionHeader(out.Message(), "CSeq") == "701 UPDATE" {
					events <- observation{kind: "submit"}
					if veto.CompareAndSwap(false, true) {
						return sipforge.ErrEndpointCapacity
					}
				}
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	request := recordingUpdateRequest(f, 701, recordingUpdatePart, []byte(recordingUpdateXML))
	f.send(t, request)
	for _, kind := range []string{"verify", "notify", "submit", "submit"} {
		got := sessionEvent(t, events)
		if got.kind != kind || (kind != "submit" && (got.xml != recordingUpdateXML || got.method != updateMethod || got.sequence != 701)) {
			t.Fatalf("recording event = %+v, want %s", got, kind)
		}
	}
	wire, response := f.readReply(t, 200, "701 UPDATE")
	sessionBody(t, response, "")
	f.send(t, request)
	replay, _ := f.readReply(t, 200, "701 UPDATE")
	if !bytes.Equal(wire, replay) {
		t.Fatal("UPDATE retransmission did not replay the exact response")
	}
	sessionNoEvent(t, events)
	_, remote := f.session.Descriptions()
	requireDescription(t, remote, []byte(recordingAnswerOffer))
}

func TestRecordingMetadataOnlyUpdateNotifiesOnReservedSuccess(t *testing.T) {
	controlled := make(chan struct{}, 1)
	accepted := make(chan string, 1)
	f := openRecordingUpdateServer(t, invite.RecordingUpdateOptions{
		Metadata: invite.RecordingMetadataCurrent,
		OnAccepted: func(_ *invite.Session, event invite.RecordingMetadataEvent) {
			accepted <- string(event.XML)
		},
	}, func(*invite.Session, invite.UpdateEvent) invite.UpdateMode {
		controlled <- struct{}{}
		return invite.UpdateManual
	}, nil)
	f.send(t, recordingUpdateRequest(f, 715, recordingUpdatePart, []byte(recordingUpdateXML)))
	sessionEvent(t, controlled)
	response, err := f.session.PrepareUpdateResponse(200, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if response.Message() != nil {
			response.Release()
		}
	}()
	index, originalVia, found := response.Message().FindHeaderByType(sip.HeaderVia, 0)
	if !found {
		t.Fatal("prepared response is missing Via")
	}
	badVia, _, err := sip.ParseHeaderValue([]byte("Via"), []byte("SIP/2.0/UDP wrong.example.test;branch=z9hG4bK-unrelated"))
	if err == nil {
		err = response.Message().ReplaceHeader(index, badVia)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendUpdateResponse(t.Context(), response); !errors.Is(err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("metadata acceptance with an unrelated Via = %v", err)
	}
	sessionNoEvent(t, accepted)
	if err := response.Message().ReplaceHeader(index, originalVia); err != nil {
		t.Fatal(err)
	}
	index, originalContact, found := response.Message().FindHeaderByType(sip.HeaderContact, 0)
	if !found {
		t.Fatal("prepared response is missing Contact")
	}
	badContact, _, err := sip.ParseHeaderValue([]byte("Contact"), []byte("<sip:changed@example.test>;+sip.src"))
	if err == nil {
		err = response.Message().ReplaceHeader(index, badContact)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendUpdateResponse(t.Context(), response); err == nil {
		t.Fatal("metadata acceptance with the opposing Contact role succeeded")
	}
	sessionNoEvent(t, accepted)
	if err := response.Message().ReplaceHeader(index, originalContact); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.session.SendUpdateResponse(ctx, response); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled metadata acceptance = %v", err)
	}
	sessionNoEvent(t, accepted)
	if err := f.session.SendUpdateResponse(t.Context(), response); err != nil {
		t.Fatal(err)
	}
	if got := sessionEvent(t, accepted); got != recordingUpdateXML {
		t.Fatalf("recording metadata = %q", got)
	}
	_, reply := f.readReply(t, 200, "715 UPDATE")
	sessionBody(t, reply, "")
}

func TestRecordingUpdatePreparedRefusalAndNativeFallback(t *testing.T) {
	for _, candidate := range []struct {
		name           string
		prepared, want int
	}{
		{"application refusal", 403, 403},
		{"error without draft", 0, 500},
		{"native refuses forbidden response", 408, 500},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			accepted := make(chan struct{}, 1)
			f := openRecordingUpdateServer(t, invite.RecordingUpdateOptions{
				Metadata: invite.RecordingMetadataCurrent,
				Verify: func(session *invite.Session, event invite.RecordingMetadataEvent) (*sipforge.SendContext, error) {
					if candidate.prepared == 0 {
						return nil, errors.New("test recording policy refusal")
					}
					dialog := session.Dialog()
					defer dialog.Release()
					return dialog.Endpoint().NewResponse(event.Request, candidate.prepared, "Recording application refusal")
				},
				OnAccepted: func(*invite.Session, invite.RecordingMetadataEvent) { accepted <- struct{}{} },
			}, nil, nil)
			f.send(t, recordingUpdateRequest(f, 702, recordingUpdatePart, []byte(recordingUpdateXML)))
			_, response := f.readReply(t, candidate.want, "702 UPDATE")
			if candidate.prepared == candidate.want && string(response.ReasonPhrase()) != "Recording application refusal" {
				t.Fatalf("application response was not preserved: %q", response.ReasonPhrase())
			}
			sessionNoEvent(t, accepted)
		})
	}
}

func TestCombinedRecordingUpdatePublishesOnlyAfterCommittedAnswer(t *testing.T) {
	const acceptedSeq, refusedSeq, missingLabelSeq, legacySeq = 710, 711, 712, 713
	var acceptedOffer = strings.ReplaceAll(strings.ReplaceAll(recordingAnswerOffer, "11 1", "11 2"), "44500", "44502")
	var nextOffer = strings.ReplaceAll(strings.ReplaceAll(acceptedOffer, "11 2", "11 3"), "44502", "44504")
	var answer = strings.ReplaceAll(acceptedOffer, "sendonly", "recvonly")
	description := pionDescription(t, []byte(answer))
	type notification struct {
		kind    string
		seq     uint32
		xml     string
		hasLive bool
		remote  *sdp.SessionDescription
		err     error
	}
	events := make(chan notification, 12)
	f := openRecordingUpdateServer(t, invite.RecordingUpdateOptions{
		Metadata: invite.RecordingMetadataCurrent, RequireLabels: true,
		Verify: func(_ *invite.Session, event invite.RecordingMetadataEvent) (*sipforge.SendContext, error) {
			events <- notification{kind: "verify", seq: event.CSeq, xml: string(event.XML), hasLive: event.Request != nil, remote: event.Offer}
			return nil, nil
		},
		OnAccepted: func(session *invite.Session, event invite.RecordingMetadataEvent) {
			_, remote := session.Descriptions()
			events <- notification{kind: "notify", seq: event.CSeq, xml: string(event.XML), hasLive: event.Request != nil, remote: remote}
		},
	}, func(session *invite.Session, event invite.UpdateEvent) invite.UpdateMode {
		if event.CSeq == acceptedSeq {
			events <- notification{kind: "answer", seq: event.CSeq, err: session.SetAnswer(description)}
			return invite.UpdateAutomatic
		}
		events <- notification{kind: "decline", seq: event.CSeq}
		return invite.UpdateManual
	}, func(endpoint *sipforge.Endpoint) {
		_, err := endpoint.RegisterModule(sipforge.Module{
			Name: "recording-update-write-order",
			TransmitResponse: func(out *sipforge.SendContext) error {
				if out.Message().StatusCode() == 200 && sessionHeader(out.Message(), "CSeq") == "710 UPDATE" {
					events <- notification{kind: "submit", seq: acceptedSeq}
				}
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	combined := func(offer string) []byte {
		return mixedFixture("outer", mimeFixture{headers: sdpField, content: []byte(offer)}, mimeFixture{headers: recordingUpdatePart, content: []byte(recordingUpdateXML)})
	}
	f.send(t, recordingUpdateRequest(f, acceptedSeq, outerMixedField, combined(acceptedOffer)))
	for _, kind := range []string{"verify", "answer", "submit", "notify"} {
		got := sessionEvent(t, events)
		if got.kind != kind || got.seq != acceptedSeq || got.err != nil {
			t.Fatalf("recording event = %+v, want %s", got, kind)
		}
		if kind == "verify" || kind == "notify" {
			if got.xml != recordingUpdateXML || got.hasLive != (kind == "verify") {
				t.Fatalf("wrong %s callback context: %+v", kind, got)
			}
			requireDescription(t, got.remote, []byte(acceptedOffer))
		}
	}
	_, response := f.readReply(t, 200, "710 UPDATE")
	requireReinviteSDP(t, response, answer)

	f.send(t, recordingUpdateRequest(f, refusedSeq, outerMixedField, combined(nextOffer)))
	for _, kind := range []string{"verify", "decline"} {
		got := sessionEvent(t, events)
		if got.kind != kind || got.seq != refusedSeq {
			t.Fatalf("recording refusal event = %+v, want %s", got, kind)
		}
	}
	f.answerUpdate(t, 488, nil)
	f.readReply(t, 488, "711 UPDATE")
	missingLabel := strings.ReplaceAll(nextOffer, "a=label:track-a\r\n", "")
	f.send(t, recordingUpdateRequest(f, missingLabelSeq, outerMixedField, combined(missingLabel)))
	f.readReply(t, 400, "712 UPDATE")
	f.send(t, recordingUpdateRequest(f, legacySeq, strings.Replace(recordingUpdatePart, "+xml", "", 1), []byte(recordingUpdateXML)))
	_, unsupported := f.readReply(t, 415, "713 UPDATE")
	if got := sessionVerifyFieldValues(unsupported, "Accept"); !strings.Contains(strings.Join(got, ","), "application/rs-metadata+xml") {
		t.Fatalf("415 did not advertise current SIPREC metadata: %v", got)
	}
	sessionNoEvent(t, events)
	_, remote := f.session.Descriptions()
	requireDescription(t, remote, []byte(acceptedOffer))
}

func TestUpdateWithoutRecordingProfileRejectsRequiredSIPREC(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{}, sipforge.TransactionServer, fullDescription, updateAllow)
	f.confirm(t, "")
	f.send(t, f.request(updateMethod, 705, "unsupported-siprec-update", f.peerContact, "Require: sIpReC\r\n", ""))
	_, reply := f.readReply(t, 420, "705 UPDATE")
	if sessionHeader(reply, "Unsupported") != "siprec" {
		t.Fatalf("Unsupported = %q", sessionHeader(reply, "Unsupported"))
	}
}

func TestRecordingUpdateRejectsUnsafeSRSAnswersBeforeSending(t *testing.T) {
	for _, candidate := range []struct {
		name, offeredPort, updatedPort, direction string
	}{
		{name: "sendonly answer", offeredPort: "44502", updatedPort: "44503", direction: "sendonly"},
		{name: "activation of a rejected stream", offeredPort: "0", updatedPort: "44503", direction: "recvonly"},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			controlled := make(chan struct{}, 1)
			accepted := make(chan string, 1)
			f := openRecordingUpdateServer(t, invite.RecordingUpdateOptions{
				Metadata: invite.RecordingMetadataCurrent,
				OnAccepted: func(_ *invite.Session, event invite.RecordingMetadataEvent) {
					accepted <- string(event.XML)
				},
			}, func(*invite.Session, invite.UpdateEvent) invite.UpdateMode {
				controlled <- struct{}{}
				return invite.UpdateManual
			}, nil)
			offer := strings.Replace(recordingAnswerOffer, "11 1", "11 2", 1)
			offer = strings.Replace(offer, "44500", candidate.offeredPort, 1)
			unsafe := strings.Replace(offer, "m=audio "+candidate.offeredPort, "m=audio "+candidate.updatedPort, 1)
			unsafe = strings.Replace(unsafe, "a=sendonly", "a="+candidate.direction, 1)
			good := strings.Replace(offer, "a=sendonly", "a=recvonly", 1)
			badAnswer := pionDescription(t, []byte(unsafe))
			goodAnswer := pionDescription(t, []byte(good))
			combined := mixedFixture("outer", mimeFixture{headers: sdpField, content: []byte(offer)}, mimeFixture{headers: recordingUpdatePart, content: []byte(recordingUpdateXML)})
			f.send(t, recordingUpdateRequest(f, 716, outerMixedField, combined))
			sessionEvent(t, controlled)
			if err := f.session.SetAnswer(badAnswer); !errors.Is(err, invite.ErrInvalidDescription) {
				t.Fatalf("staging invalid recording answer = %v", err)
			}
			badDraft, err := f.session.PrepareUpdateResponse(200, "", badAnswer)
			defer badDraft.Release()
			if !errors.Is(err, invite.ErrInvalidDescription) {
				t.Fatalf("preparing invalid recording answer = %v", err)
			}
			draft, err := f.session.PrepareUpdateResponse(200, "", goodAnswer)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if draft.Message() != nil {
					draft.Release()
				}
			}()
			body, err := invite.NewDescriptionBody(badAnswer)
			if err == nil {
				err = draft.Message().SetBody(body)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := f.session.SendUpdateResponse(t.Context(), draft); !errors.Is(err, invite.ErrInvalidDescription) {
				t.Fatalf("submitting an edited invalid recording answer = %v", err)
			}
			sessionNoEvent(t, accepted)
			f.answerUpdate(t, 200, goodAnswer)
			_, response := f.readReply(t, 200, "716 UPDATE")
			requireReinviteSDP(t, response, good)
			if got := sessionEvent(t, accepted); got != recordingUpdateXML {
				t.Fatalf("metadata after correct answer = %q", got)
			}
		})
	}
}

func TestRecordingUpdateRejectsSRSAddingStreamsWithoutMetadata(t *testing.T) {
	callbacks := make(chan string, 4)
	f := openRecordingUpdateServerRole(t, invite.RecordingSRC, invite.RecordingUpdateOptions{
		Metadata: invite.RecordingMetadataCurrent, RequireLabels: true,
		Verify: func(*invite.Session, invite.RecordingMetadataEvent) (*sipforge.SendContext, error) {
			callbacks <- "verify"
			return nil, nil
		},
		OnAccepted: func(*invite.Session, invite.RecordingMetadataEvent) { callbacks <- "notify" },
	}, func(*invite.Session, invite.UpdateEvent) invite.UpdateMode {
		callbacks <- "control"
		return invite.UpdateManual
	}, nil)
	previous := strings.Replace(recordingAnswerOffer, "sendonly", "recvonly", 1)
	offer := strings.Replace(previous, "11 1", "11 2", 1)
	offer += "m=video 44900 RTP/AVP 96\r\na=recvonly\r\n"
	request := recordingUpdateRequest(f, 717, sdpField, []byte(offer))
	request = bytes.Replace(request, []byte(";+sip.src\r\n"), []byte(";+sip.srs\r\n"), 1)
	f.send(t, request)
	f.readReply(t, 488, "717 UPDATE")
	sessionNoEvent(t, callbacks)
	_, remote := f.session.Descriptions()
	requireDescription(t, remote, []byte(previous))

	offer = strings.Replace(previous, "11 1", "11 2", 1)
	offer = strings.Replace(offer, "a=label:track-a\r\n", "", 1)
	request = recordingUpdateRequest(f, 718, sdpField, []byte(offer))
	request = bytes.Replace(request, []byte(";+sip.src\r\n"), []byte(";+sip.srs\r\n"), 1)
	f.send(t, request)
	if got := sessionEvent(t, callbacks); got != "control" {
		t.Fatalf("ordinary SDP-only request callback = %q", got)
	}
	answer := strings.Replace(offer, "a=recvonly", "a=sendonly", 1)
	f.answerUpdate(t, 200, pionDescription(t, []byte(answer)))
	f.readReply(t, 200, "718 UPDATE")
	sessionNoEvent(t, callbacks)
}

func TestRecordingUpdateVerificationLosesToConcurrentDialogEnd(t *testing.T) {
	verifying := make(chan struct{}, 1)
	releaseVerify := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(releaseVerify) })
	accepted := make(chan struct{}, 1)
	f := openRecordingUpdateServer(t, invite.RecordingUpdateOptions{
		Metadata: invite.RecordingMetadataCurrent,
		Verify: func(*invite.Session, invite.RecordingMetadataEvent) (*sipforge.SendContext, error) {
			verifying <- struct{}{}
			<-releaseVerify
			return nil, nil
		},
		OnAccepted: func(*invite.Session, invite.RecordingMetadataEvent) { accepted <- struct{}{} },
	}, nil, nil)
	t.Cleanup(unblock)
	f.send(t, recordingUpdateRequest(f, 714, recordingUpdatePart, []byte(recordingUpdateXML)))
	sessionEvent(t, verifying)
	end, err := f.session.PrepareEnd(invite.Cause{})
	if err != nil {
		t.Fatal(err)
	}
	defer end.Release()
	if err := end.Send(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, bye := sessionUDPRequest(t, f.peer, sip.MethodBye)
	unblock()
	f.readReply(t, 487, "714 UPDATE")
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
	sessionNoEvent(t, accepted)
}
