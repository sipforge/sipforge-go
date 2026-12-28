package invite_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const recordingReinviteXML = `<?xml version="1.0" encoding="UTF-8"?><recording xmlns="urn:ietf:params:xml:ns:recording:1"/>`
const recordingReinviteMIME = "Content-Type: application/rs-metadata+xml\r\nContent-Disposition: recording-session\r\n"

func recordingReinviteFixture(t *testing.T, reliable bool, opts invite.RecordingUpdateOptions, configure ...func(*invite.SessionOptions)) (*reinviteFixture, <-chan invite.ReinviteEvent) {
	t.Helper()
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
	transport, peer := sessionUDP(t, endpoint)
	if reliable {
		if err := service.EnableReliableProgress(); err != nil {
			t.Fatal(err)
		}
	}
	f := &reinviteFixture{
		endpoint: endpoint, transport: transport, peer: peer,
		states: make(chan invite.StateEvent, 8), media: make(chan invite.ExchangeResult, 8),
		target: "sip:recorder@" + transport.LocalAddr().String(),
	}
	control := make(chan invite.ReinviteEvent, 4)
	initial := make(chan sessionServerResult, 1)
	options := invite.SessionOptions{
		RecordingRole:    invite.RecordingSRS,
		RecordingUpdates: opts,
		OnState:          func(_ *invite.Session, event invite.StateEvent) { f.states <- event },
		OnExchange:       func(_ *invite.Session, event invite.ExchangeResult) { f.media <- event },
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			control <- event
			return invite.ReinviteManual
		},
	}
	if reliable {
		options.Reliability = invite.ReliabilitySupported
	}
	for _, apply := range configure {
		apply(&options)
	}
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "test-recording-reinvite-session",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodInvite {
				return false
			}
			session, err := service.NewServer(in, invite.ServerOptions{
				SessionOptions: options,
				Dialog:         sipforge.ServerDialogOptions{ContactText: []byte("<" + f.target + ">;+sip.srs")},
			})
			initial <- sessionServerResult{session, err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := sessionPeerAddress(peer).String()
	contact := "sip:source@" + remote
	request := sessionWireInvite(f.target, contact, remote, "UDP", "Require: siprec\r\n"+sdpField, []byte(recordingAnswerOffer))
	request = bytes.Replace(request, []byte("Contact: <"+contact+">"), []byte("Contact: <"+contact+">;+sip.src"), 1)
	f.send(t, request)
	f.session = sessionServer(t, initial)
	answer := strings.Replace(recordingAnswerOffer, "sendonly", "recvonly", 1)
	sessionSendResponse(t, f.session, invite.Null, 200, "", pionDescription(t, []byte(answer)))
	_, response := f.response(t, sessionRequestSequence, 200)
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.local, f.remote = sessionHeader(response, "To"), sessionHeader(response, "From")
	f.dialog = sessionHeader(response, "Call-ID")
	f.send(t, sessionWireACK(f.target, remote, "UDP", f.local, sessionRequestSequence, ""))
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, f.media)
	return f, control
}

func recordingModificationContact(f *reinviteFixture) string {
	return fmt.Sprintf("Contact: <sip:source@%s>;+sip.src\r\n", sessionPeerAddress(f.peer))
}

func TestRecordingReinviteMetadataCombinedRefusalsAndReplay(t *testing.T) {
	verified := make(chan uint32, 4)
	accepted := make(chan string, 4)
	f, control := recordingReinviteFixture(t, false, invite.RecordingUpdateOptions{
		Metadata:      invite.RecordingMetadataCurrent,
		RequireLabels: true,
		Verify: func(session *invite.Session, event invite.RecordingMetadataEvent) (*sipforge.SendContext, error) {
			verified <- event.CSeq
			switch string(event.XML) {
			case "refuse", "wrong-via":
				dialog := session.Dialog()
				defer dialog.Release()
				out, err := dialog.Endpoint().NewResponse(event.Request, 488, "Recording policy refusal")
				if err != nil {
					return nil, err
				}
				if string(event.XML) == "wrong-via" {
					index, _, _ := out.Message().FindHeaderByType(sip.HeaderVia, 0)
					via, _, err := sip.ParseHeaderValue([]byte("Via"), []byte("SIP/2.0/UDP 192.0.2.1;branch=z9hG4bK-unrelated"))
					if err == nil {
						err = out.Message().ReplaceHeader(index, via)
					}
					if err != nil {
						out.Release()
						return nil, err
					}
				}
				return out, errors.New("test declined a recording update")
			case "fallback":
				return nil, errors.New("test declined without an explicit refusal")
			case "application-extension":
				dialog := session.Dialog()
				defer dialog.Release()
				out, err := dialog.Endpoint().NewResponse(event.Request, 421, "Recording extension required")
				if err != nil {
					return nil, err
				}
				row, err := sip.NewGenericHeader([]byte("Require"), []byte("application-recording-extension"))
				if err == nil {
					err = out.Message().AppendHeader(row)
				}
				if err != nil {
					out.Release()
					return nil, err
				}
				return out, errors.New("test requires an application extension")
			default:
				return nil, nil
			}
		},
		OnAccepted: func(session *invite.Session, event invite.RecordingMetadataEvent) {
			_, remote := session.Descriptions()
			accepted <- fmt.Sprintf("%s:%d", event.XML, remote.MediaDescriptions[0].MediaName.Port.Value)
		},
	})
	previous := strings.Replace(recordingAnswerOffer, "sendonly", "recvonly", 1)
	offered := strings.Replace(recordingAnswerOffer, "44500", "44999", 1)
	answer := strings.Replace(offered, "sendonly", "recvonly", 1)
	boundary := "recording-reinvite-combined"
	fields := recordingModificationContact(f) + "Content-Type: multipart/mixed;boundary=" + boundary + "\r\n"
	for index, test := range []struct {
		metadata, description, headers string
		status                         int
		verify                         bool
	}{
		{recordingReinviteXML, strings.ReplaceAll(offered, "a=label:track-a\r\n", ""), recordingReinviteMIME, 400, false},
		{recordingReinviteXML, offered, "Content-Type: application/rs-metadata\r\nContent-Disposition: recording-session\r\n", 415, false},
		{"refuse", offered, recordingReinviteMIME, 488, true},
		{"fallback", offered, recordingReinviteMIME, 500, true},
		{"wrong-via", offered, recordingReinviteMIME, 500, true},
		{"application-extension", offered, recordingReinviteMIME, 421, true},
		{recordingReinviteXML, offered, recordingReinviteMIME, 200, true},
	} {
		sequence := sessionRequestSequence + index + 1
		branch := fmt.Sprintf("recording-combined-%d", sequence)
		body := mixedFixture(boundary,
			mimeFixture{headers: test.headers, content: []byte(test.metadata)},
			mimeFixture{headers: sdpField, content: []byte(test.description)},
		)
		request := f.request("INVITE", branch, sequence, fields, body)
		f.send(t, request)
		if test.verify && sessionEvent(t, verified) != uint32(sequence) {
			t.Fatal("verifier did not receive the current transaction")
		}
		if test.status == 200 {
			event := sessionEvent(t, control)
			if event.Offer == nil || event.CSeq != uint32(sequence) {
				t.Fatalf("recording re-INVITE control = %+v", event)
			}
			sessionNoEvent(t, accepted)
			f.answer(t, 200, "", pionDescription(t, []byte(answer)))
		}
		wire, reply := f.response(t, sequence, test.status)
		if test.metadata == "refuse" && string(reply.ReasonPhrase()) != "Recording policy refusal" {
			t.Fatalf("custom refusal lost its reason: %s", reply.ReasonPhrase())
		}
		if test.status == 415 && !strings.Contains(sessionHeader(reply, "Accept"), "application/rs-metadata+xml") {
			t.Fatalf("415 omits the current recording media type: %s", sessionHeader(reply, "Accept"))
		}
		if test.status == 421 && (string(reply.ReasonPhrase()) != "Recording extension required" ||
			strings.Contains(string(wire), "100rel") || sessionHeader(reply, "Require") != "application-recording-extension") {
			t.Fatalf("application refusal changed: %q", wire)
		}
		if test.status == 200 {
			if got, want := sessionEvent(t, accepted), recordingReinviteXML+":44999"; got != want {
				t.Fatalf("accepted recording metadata and active port = %q, want %q", got, want)
			}
			f.send(t, request)
			if replay, _ := f.response(t, sequence, 200); !bytes.Equal(wire, replay) {
				t.Fatal("answered recording re-INVITE did not replay the same response")
			}
		} else {
			f.checkMedia(t, previous, recordingAnswerOffer)
			sessionNoEvent(t, control)
		}
		f.send(t, f.request("ACK", branch, sequence, "", nil))
		sessionNoEvent(t, accepted)
		sessionNoEvent(t, verified)
	}
}

func TestRecordingReinviteOfferlessNotifiesAfterACKOrReliableAcceptance(t *testing.T) {
	for _, test := range []struct {
		name        string
		reliable    bool
		noACKAnswer bool
	}{
		{name: "final offer and ACK"},
		{name: "reliable offer and PRACK before final acceptance", reliable: true},
		{name: "missing ACK answer suppresses metadata", noACKAnswer: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			accepted := make(chan string, 2)
			prackWritten := make(chan struct{}, 1)
			finalTransmitted, confirmWrite := make(chan struct{}, 1), make(chan struct{})
			defer func() {
				if confirmWrite != nil {
					close(confirmWrite)
				}
			}()
			allowWriteConfirmation := confirmWrite
			sequence := sessionRequestSequence + 1
			f, control := recordingReinviteFixture(t, test.reliable, invite.RecordingUpdateOptions{
				Metadata: invite.RecordingMetadataCurrent,
				OnAccepted: func(session *invite.Session, event invite.RecordingMetadataEvent) {
					_, remote := session.Descriptions()
					accepted <- fmt.Sprintf("%s:%d", event.XML, remote.MediaDescriptions[0].MediaName.Port.Value)
				},
			}, func(options *invite.SessionOptions) {
				if test.reliable {
					options.OnTransaction = func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
						if event.Kind != sipforge.TransactionTransmit || event.StatusCode != 200 {
							return
						}
						info := tx.Info()
						if info.CSeq == uint32(sequence+1) && string(info.Method.Token()) == "PRACK" {
							prackWritten <- struct{}{}
						}
						if info.CSeq == uint32(sequence) && info.Method.Kind() == sip.MethodInvite {
							finalTransmitted <- struct{}{}
							<-allowWriteConfirmation
						}
					}
				}
			})
			fields := recordingModificationContact(f) + recordingReinviteMIME
			if test.reliable {
				fields += "Require: 100rel\r\n"
			}
			f.send(t, f.request("INVITE", "recording-offerless", sequence, fields, []byte(recordingReinviteXML)))
			if event := sessionEvent(t, control); event.Offer != nil || event.CSeq != uint32(sequence) {
				t.Fatalf("recording re-INVITE should remain offerless: %+v", event)
			}
			answer := strings.Replace(recordingAnswerOffer, "44500", "45001", 1)
			if test.reliable {
				f.answer(t, 183, "", nil)
				_, progress := f.response(t, sequence, 183)
				if len(progress.Body().Bytes()) == 0 {
					t.Fatal("reliable response did not contain offer")
				}
				ack := fmt.Sprintf("RAck: %s %d INVITE\r\n", sessionHeader(progress, "RSeq"), sequence)
				f.send(t, f.request("PRACK", "recording-offerless-prack", sequence+1, ack+sdpField, []byte(answer)))
				_, response := sessionUDPRead(t, f.peer)
				if response.StatusCode() != 200 || sessionHeader(response, "CSeq") != fmt.Sprintf("%d PRACK", sequence+1) {
					t.Fatalf("reliable answer not accepted: %d %s", response.StatusCode(), sessionHeader(response, "CSeq"))
				}
				sessionEvent(t, prackWritten)
				sessionNoEvent(t, accepted)
				for {
					event := sessionEvent(t, f.media)
					if event.Err != nil {
						t.Fatalf("reliable SDP exchange failed: %+v", event)
					}
					if !event.Preview {
						break
					}
				}
				dialog := f.session.Dialog()
				defer dialog.Release()
				observed := make(chan struct{}, 1)
				usage, err := dialog.AddUsage(sipforge.DialogUsageOptions{
					Priority: 100,
					ObserveACK: func(_ *sipforge.Dialog, _ *sipforge.ReceiveContext) {
						select {
						case observed <- struct{}{}:
						default:
						}
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				defer usage.Release()
				out, err := f.session.PrepareReinviteResponse(200, "", nil)
				if err != nil {
					t.Fatal(err)
				}
				sent := make(chan error, 1)
				go func() {
					err := f.session.SendReinviteResponse(t.Context(), out)
					if err != nil {
						out.Release()
					}
					sent <- err
				}()
				sendResult := sent
				select {
				case <-finalTransmitted:
				case err := <-sendResult:
					if err != nil {
						t.Fatalf("send final re-INVITE response: %v", err)
					}
					sendResult = nil
					sessionEvent(t, finalTransmitted)
				case <-time.After(sessionTestWait):
					t.Fatal("final re-INVITE response did not reach its transaction callback")
				}
				_, final := f.response(t, sequence, 200)
				if bytes := final.Body().Bytes(); len(bytes) != 0 {
					t.Fatalf("reliable exchange sent duplicate SDP in final: %q", bytes)
				}
				f.send(t, f.request("ACK", "recording-offerless-ack", sequence, "", nil))
				sessionEvent(t, observed)
				sessionNoEvent(t, f.media)
				sessionNoEvent(t, accepted)
				close(confirmWrite)
				confirmWrite = nil
				if sendResult != nil {
					if err := sessionEvent(t, sendResult); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				f.answer(t, 200, "", nil)
				_, final := f.response(t, sequence, 200)
				if len(final.Body().Bytes()) == 0 {
					t.Fatal("final response did not contain offer")
				}
				sessionNoEvent(t, accepted)
				if test.noACKAnswer {
					f.send(t, f.request("ACK", "recording-offerless-ack", sequence, "", nil))
					if event := sessionEvent(t, f.media); event.Err == nil {
						t.Fatalf("offerless exchange succeeded without an ACK answer: %+v", event)
					}
					f.checkMedia(t, strings.Replace(recordingAnswerOffer, "sendonly", "recvonly", 1), recordingAnswerOffer)
					sessionNoEvent(t, accepted)
					return
				}
				f.send(t, f.request("ACK", "recording-offerless-ack", sequence, sdpField, []byte(answer)))
			}
			if got, want := sessionEvent(t, accepted), recordingReinviteXML+":45001"; got != want {
				t.Fatalf("accepted recording metadata and active port = %q, want %q", got, want)
			}
			sessionNoEvent(t, accepted)
		})
	}
}

func TestRecordingReinviteOfferlessSRSCannotAddStreams(t *testing.T) {
	current := strings.Replace(recordingAnswerOffer, "sendonly", "recvonly", 1)
	newStream := current + "m=video 45003 RTP/AVP 96\r\na=rtpmap:96 VP8/90000\r\na=recvonly\r\n"
	for _, code := range []int{183, 200} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			expanded := pionDescription(t, []byte(newStream))
			f, control := recordingReinviteFixture(t, code == 183,
				invite.RecordingUpdateOptions{Metadata: invite.RecordingMetadataCurrent},
				func(options *invite.SessionOptions) {
					options.LocalReinviteOffer = func(_ *invite.Session, _ invite.ReinviteEvent) (*sdp.SessionDescription, error) {
						return expanded, nil
					}
				})
			sequence := sessionRequestSequence + 1
			fields := recordingModificationContact(f)
			if code == 183 {
				fields += "Require: 100rel\r\n"
			}
			f.send(t, f.request("INVITE", "recording-added-stream", sequence, fields, nil))
			sessionEvent(t, control)
			if event := sessionEvent(t, f.media); event.Err == nil {
				t.Fatal("LocalReinviteOffer added a stream to an SRS offer")
			}
			if out, err := f.session.PrepareReinviteResponse(code, "", expanded); err == nil {
				out.Release()
				t.Fatalf("prepared %d with an added SRS stream", code)
			}
			out, err := f.session.PrepareReinviteResponse(code, "", pionDescription(t, []byte(current)))
			if err != nil {
				t.Fatal(err)
			}
			body, err := invite.NewDescriptionBody(expanded)
			if err == nil {
				err = out.Message().SetBody(body)
			}
			if err != nil {
				out.Release()
				t.Fatal(err)
			}
			if err := f.session.SendReinviteResponse(t.Context(), out); err == nil {
				t.Fatalf("submitted %d with an edited SDP adding an SRS stream", code)
			}
			out.Release()
			f.answer(t, 488, "", nil)
			f.response(t, sequence, 488)
			f.send(t, f.request("ACK", "recording-added-stream", sequence, "", nil))
		})
	}
}
