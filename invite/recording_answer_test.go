package invite_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const recordingAnswerOffer = "v=0\r\no=recorder 11 1 IN IP4 192.0.2.45\r\ns=Recording\r\n" +
	"c=IN IP4 192.0.2.45\r\nt=0 0\r\nm=audio 44500 RTP/AVP 0\r\na=sendonly\r\na=label:track-a\r\n"

func TestRecordingServerRequiresUsableSRCSDP(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
	transport, peer := sessionUDP(t, endpoint)
	received := make(chan sessionServerResult, 1)
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "native-siprec-usable-offer-test",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			session, err := service.NewServer(in, invite.ServerOptions{
				SessionOptions:    invite.SessionOptions{RecordingRole: invite.RecordingSRS},
				RecordingMetadata: invite.RecordingMetadataCurrent,
				Languages:         []string{"en"},
			})
			received <- sessionServerResult{session, err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := sessionPeerAddress(peer).String()
	contact := "sip:source@" + remote
	fields := "Require: siprec\r\n" + sdpField + "Content-Disposition: session;handling=optional\r\nContent-Language: da\r\n"
	request := string(sessionWireInvite("sip:recorder@"+transport.LocalAddr().String(), contact, remote, "UDP", fields, []byte(recordingAnswerOffer)))
	request = strings.Replace(request, "Contact: <"+contact+">", "Contact: <"+contact+">;+sip.src", 1)
	sessionUDPWrite(t, peer, transport.LocalAddr(), []byte(request))
	result := sessionEvent(t, received)
	if result.session != nil {
		result.session.Release()
	}
	if result.session != nil || !errors.Is(result.err, invite.ErrInvalidDescription) {
		t.Fatalf("optional unusable SDP opened a recording session: %v", result.err)
	}
}

func TestRecordingClientValidatesPeerInitialSuccess(t *testing.T) {
	for _, candidate := range []struct {
		name, marker, direction string
		preview, valid          bool
		reliableEarlyOffer      bool
	}{
		{name: "wrong role", marker: "+sip.src", direction: "recvonly"},
		{name: "unsafe answer after valid preview", marker: "+sip.srs", direction: "sendonly", preview: true},
		{name: "missing final SDP after valid preview", marker: "+sip.srs", preview: true},
		{name: "changed final port retains first answer", marker: "+sip.srs", direction: "recvonly", preview: true, valid: true},
		{name: "reliable early offer cannot replace final exchange", marker: "+sip.src", direction: "sendonly", preview: true, reliableEarlyOffer: true},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
			transport, peer := sessionUDP(t, endpoint)
			remote := "sip:recorder@" + sessionPeerAddress(peer).String()
			localMarker, localRole := "+sip.src", invite.RecordingSRC
			reliability := invite.ReliabilityDisabled
			if candidate.reliableEarlyOffer {
				localMarker, localRole = "+sip.srs", invite.RecordingSRS
				reliability = invite.ReliabilitySupported
				if err := service.EnableReliableProgress(); err != nil {
					t.Fatal(err)
				}
			}
			dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
				LocalText:   []byte("<sip:source@example.test>"),
				RemoteText:  []byte("<sip:recorder@example.test>"),
				ContactText: []byte("<sip:source@" + transport.LocalAddr().String() + ">;" + localMarker),
				TargetText:  []byte(remote),
			})
			if err != nil {
				t.Fatal(err)
			}
			defer dialog.Release()
			exchanges := make(chan invite.ExchangeResult, 2)
			states := make(chan invite.StateEvent, 6)
			session, err := service.NewClient(dialog, invite.SessionOptions{
				RecordingRole: localRole,
				Reliability:   reliability,
				OnExchange:    func(_ *invite.Session, event invite.ExchangeResult) { exchanges <- event },
				OnState:       func(_ *invite.Session, event invite.StateEvent) { states <- event },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Release()
			var offer *sdp.SessionDescription
			if !candidate.reliableEarlyOffer {
				offer = pionDescription(t, []byte(recordingAnswerOffer))
			}
			out, err := session.PrepareInvite(offer)
			if err != nil {
				t.Fatal(err)
			}
			require, _, err := sip.ParseHeaderValue([]byte("Require"), []byte("siprec"))
			if err == nil {
				err = out.Message().AppendHeader(require)
			}
			if err != nil {
				out.Release()
				t.Fatal(err)
			}
			result, pending, err := session.SendInvite(t.Context(), out, transport, sessionPeerAddress(peer), invite.ClientSendOptions{})
			if err != nil {
				out.Release()
				t.Fatal(err)
			}
			if pending || result.Err != nil {
				t.Fatalf("initial send = %+v, pending %t", result, pending)
			}
			_, request := sessionUDPRequest(t, peer, sip.MethodInvite)
			if candidate.reliableEarlyOffer {
				wire := string(reliableResponse(request, 183, "recording-peer", remote, "Require: 100rel\r\nRSeq: 19\r\n", recordingAnswerOffer))
				wire = strings.Replace(wire, "Contact: <"+remote+">", "Contact: <"+remote+">;+sip.src", 1)
				sessionUDPWrite(t, peer, transport.LocalAddr(), []byte(wire))
				_, prack := readReliablePRACK(t, peer, request, 19, sessionHeader(request, "To")+";tag=recording-peer", remote)
				answer, err := invite.InspectDescription(prack)
				if err != nil || answer == nil || len(answer.MediaDescriptions) != 1 || answer.MediaDescriptions[0].MediaName.Port.Value != 0 {
					t.Fatalf("early recording offer was not rejected by PRACK: %v, %v", answer, err)
				}
				sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(prack, 200, "OK", "", "", ""))
			} else if candidate.preview {
				preview := strings.Replace(recordingAnswerOffer, "sendonly", "recvonly", 1)
				wire := string(sessionResponse(request, 183, "Session Progress", "recording-peer", remote, preview))
				wire = strings.Replace(wire, "Contact: <"+remote+">", "Contact: <"+remote+">;+sip.srs", 1)
				sessionUDPWrite(t, peer, transport.LocalAddr(), []byte(wire))
				event := sessionEvent(t, exchanges)
				if event.Err != nil || !event.Preview {
					t.Fatalf("valid first recording answer was not published as a preview: %+v", event)
				}
			}
			var sdp string
			if candidate.direction != "" {
				sdp = strings.Replace(recordingAnswerOffer, "sendonly", candidate.direction, 1)
				sdp = strings.Replace(sdp, "44500", "44700", 1)
			}
			wire := string(sessionResponse(request, 200, "OK", "recording-peer", remote, sdp))
			wire = strings.Replace(wire, "Contact: <"+remote+">", "Contact: <"+remote+">;"+candidate.marker, 1)
			sessionUDPWrite(t, peer, transport.LocalAddr(), []byte(wire))
			if !candidate.valid {
				if event := sessionEvent(t, exchanges); event.Err == nil {
					t.Fatalf("invalid recording success completed the exchange: %+v", event)
				}
			}
			_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
			sessionACKIdentity(t, ack, request, "recording-peer")
			sessionBody(t, ack, "")
			if candidate.valid {
				for event := sessionEvent(t, states); event.State != invite.Confirmed; event = sessionEvent(t, states) {
					if event.State == invite.Disconnected {
						t.Fatalf("recording session rejected a valid final answer: %+v", event)
					}
				}
				_, remoteAnswer := session.Descriptions()
				if remoteAnswer == nil || len(remoteAnswer.MediaDescriptions) != 1 || remoteAnswer.MediaDescriptions[0].MediaName.Port.Value != 44500 {
					t.Fatalf("final SDP replaced the first answer: %+v", remoteAnswer)
				}
				return
			}
			_, bye := sessionUDPRequest(t, peer, sip.MethodBye)
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(bye, 200, "OK", "", "", ""))
		})
	}
}

func TestRecordingServerRejectsUnsafePeerACKAnswer(t *testing.T) {
	for _, candidate := range []struct {
		name              string
		queueBYE, vetoBYE bool
	}{
		{name: "automatic teardown"},
		{name: "queued teardown", queueBYE: true},
		{name: "queued teardown veto", queueBYE: true, vetoBYE: true},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			testRecordingServerRejectsUnsafePeerACKAnswer(t, candidate.queueBYE, candidate.vetoBYE)
		})
	}
}

func testRecordingServerRejectsUnsafePeerACKAnswer(t *testing.T, queueBYE, vetoBYE bool) {
	t.Helper()
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
	transport, peer := sessionUDP(t, endpoint)
	received := make(chan sessionServerResult, 1)
	exchanges := make(chan invite.ExchangeResult, 1)
	states := make(chan invite.StateEvent, 4)
	veto := errors.New("queued BYE transmit veto")
	address := transport.LocalAddr().String()
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "native-recording-ack-answer-test",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodInvite {
				return false
			}
			session, err := service.NewServer(in, invite.ServerOptions{
				SessionOptions: invite.SessionOptions{
					RecordingRole: invite.RecordingSRC,
					OnExchange:    func(_ *invite.Session, event invite.ExchangeResult) { exchanges <- event },
					OnState:       func(_ *invite.Session, event invite.StateEvent) { states <- event },
				},
				Dialog: sipforge.ServerDialogOptions{ContactText: []byte("<sip:source@" + address + ">;+sip.src")},
			})
			received <- sessionServerResult{session, err}
			return true
		},
		TransmitRequest: func(out *sipforge.SendContext) error {
			if vetoBYE && sessionHeader(out.Message(), "X-Queued-BYE") != "" {
				return veto
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := sessionPeerAddress(peer).String()
	contact := "sip:recorder@" + remote
	request := string(sessionWireInvite("sip:source@"+address, contact, remote, "UDP", "Require: siprec\r\n", nil))
	request = strings.Replace(request, "Contact: <"+contact+">", "Contact: <"+contact+">;+sip.srs", 1)
	sessionUDPWrite(t, peer, transport.LocalAddr(), []byte(request))
	session := sessionServer(t, received)
	sessionSendResponse(t, session, invite.Null, 200, "", pionDescription(t, []byte(recordingAnswerOffer)))
	_, response := sessionUDPRead(t, peer)
	if response.StatusCode() != 200 {
		t.Fatalf("initial recording INVITE response = %d", response.StatusCode())
	}
	sessionState(t, states, invite.Null, invite.Connecting)
	if queueBYE {
		end, err := session.PrepareEnd(invite.Cause{Code: 200})
		if err != nil {
			t.Fatal(err)
		}
		defer end.Release()
		row, err := sip.NewGenericHeader([]byte("X-Queued-BYE"), []byte("selected"))
		if err == nil {
			err = end.Message().AppendHeader(row)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := end.Send(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK("sip:source@"+address, remote, "UDP", sessionHeader(response, "To"), sessionRequestSequence, recordingAnswerOffer))
	if event := sessionEvent(t, exchanges); event.Err == nil {
		t.Fatalf("unsafe recording ACK completed the exchange: %+v", event)
	}
	_, bye := sessionUDPRequest(t, peer, sip.MethodBye)
	if got := sessionHeader(bye, "X-Queued-BYE"); (got != "") != (queueBYE && !vetoBYE) {
		t.Fatalf("unexpected queued-BYE marker on wire: %q", got)
	}
	if session.Info().Participating {
		t.Fatal("recording still participating after invalid ACK")
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(bye, 200, "OK", "", "", ""))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	terminal := sessionState(t, states, invite.Confirmed, invite.Disconnected)
	if terminal.Cause.Code != 488 || !errors.Is(terminal.Cause.Err, invite.ErrInvalidDescription) || vetoBYE && !errors.Is(terminal.Cause.Err, veto) {
		t.Fatalf("invalid recording ACK lost the disconnect cause: %+v", terminal.Cause)
	}
}
