package recording_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/recording"
	"github.com/sipforge/sipforge-go/sip"
)

const recUpdateXML = `<?xml version="1.0" encoding="UTF-8"?><recording xmlns="urn:ietf:params:xml:ns:recording:1"><stream stream_id="YQ=="><label>track-a</label></stream><name>recording-update-xml-canary</name></recording>`
const recUpdateSDP = "Content-Type: application/sdp\r\n"
const recUpdateMetadata = "Content-Type: application/rs-metadata+xml\r\nContent-Disposition: recording-session\r\n"
const recUpdateMixed = "Content-Type: multipart/mixed;boundary=recording-update\r\n"

type recUpdatePeer struct {
	session            *recording.Session
	transport          *sipforge.Transport
	conn               *net.UDPConn
	from, to, target   string
	callID, ownContact string
}

func recOpenUpdatePeer(t *testing.T, endpoint *sipforge.Endpoint, native *invite.Service,
	policy recording.UpdateOptions, callbacks invite.SessionOptions,
) *recUpdatePeer {
	t.Helper()
	service, err := recording.Register(native, recording.VerifyOptions{Updates: policy})
	if err != nil {
		t.Fatal(err)
	}
	f := &recUpdatePeer{
		transport: recUDP(t, endpoint), conn: recRawPeer(t),
	}
	f.target = "sip:recording-target@" + f.transport.LocalAddr().String()
	f.ownContact = "sip:wire-src@" + f.conn.LocalAddr().String()
	type admission struct {
		session *recording.Session
		err     error
	}
	admitted := make(chan admission, 1)
	states := make(chan invite.StateEvent, 8)
	callbacks.OnState = func(_ *invite.Session, state invite.StateEvent) { states <- state }
	_, err = endpoint.RegisterModule(sipforge.Module{Name: "test-siprec-update-initial-admission",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if !recording.RecognizeInvitation(in.Message(), recording.SRC) {
				return false
			}
			session, err := service.NewServer(in, invite.ServerOptions{
				Dialog:         sipforge.ServerDialogOptions{ContactText: []byte("<" + f.target + ">")},
				SessionOptions: callbacks,
			})
			admitted <- admission{session, err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fields := "Require: siprec\r\nAllow: INVITE, ACK, PRACK, UPDATE, BYE\r\nSupported: 100rel\r\n" + recUpdateSDP
	f.send(t, recInviteWire(f.transport.LocalAddr().String(), f.conn.LocalAddr().String(), ">;+sip.src", fields, []byte(recOffer)))
	got := recAwait(t, admitted)
	if got.err != nil || got.session == nil {
		t.Fatalf("admit initial recording INVITE: %v", got.err)
	}
	f.session = got.session
	t.Cleanup(f.session.Release)
	draft, err := f.session.PrepareResponse(200, "", recDescription(t, recAnswer), nil)
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := f.session.SendResponse(t.Context(), draft)
	if err != nil {
		draft.Release()
	}
	if err != nil || pending || result.Err != nil {
		t.Fatalf("initial recording success: %+v, %t, %v", result, pending, err)
	}
	_, initial := f.response(t, "78 INVITE", 200)
	f.from, f.to, f.callID = recField(initial, "From"), recField(initial, "To"), recField(initial, "Call-ID")
	f.send(t, f.request("ACK", 78, "initial-ack", "", nil))
	for recAwait(t, states).State != invite.Confirmed {
	}
	return f
}

func (f *recUpdatePeer) send(t *testing.T, wire []byte) {
	t.Helper()
	if n, err := f.conn.WriteToUDPAddrPort(wire, f.transport.LocalAddr()); err != nil || n != len(wire) {
		t.Fatalf("raw recording fixture write %d of %d: %v", n, len(wire), err)
	}
}

func (f *recUpdatePeer) request(method string, cseq uint32, branch, fields string, body []byte) []byte {
	return fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-%s;rport\r\n"+
		"From: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\nMax-Forwards: 70\r\n"+
		"Contact: <%s>;+sip.src\r\n%sContent-Length: %d\r\n\r\n%s",
		method, f.target, f.conn.LocalAddr(), branch, f.from, f.to, f.callID, cseq, method, f.ownContact, fields, len(body), body)
}

func (f *recUpdatePeer) response(t *testing.T, cseq string, code int) ([]byte, *sip.Message) {
	t.Helper()
	if err := f.conn.SetReadDeadline(time.Now().Add(recWait)); err != nil {
		t.Fatal(err)
	}
	for {
		var frame [8192]byte
		n, from, err := f.conn.ReadFromUDPAddrPort(frame[:])
		if err != nil {
			t.Fatalf("waiting for %d %s: %v", code, cseq, err)
		}
		message := recParse(t, frame[:n])
		if message.StatusCode() == 100 && code != 100 {
			continue
		}
		if from != f.transport.LocalAddr() || message.StatusCode() != code || recField(message, "CSeq") != cseq {
			t.Fatalf("received %d %q from %v, want %d %q from %v", message.StatusCode(), recField(message, "CSeq"), from, code, cseq, f.transport.LocalAddr())
		}
		return bytes.Clone(frame[:n]), message
	}
}

func (f *recUpdatePeer) respond(t *testing.T, ctx context.Context, method string, code int, description *sdp.SessionDescription) {
	t.Helper()
	var response *sipforge.SendContext
	var err error
	var send func(context.Context, *sipforge.SendContext) error
	switch method {
	case "UPDATE":
		response, err = f.session.PrepareUpdateResponse(code, "", description)
		send = f.session.SendUpdateResponse
	case "INVITE":
		response, err = f.session.PrepareReinviteResponse(code, "", description)
		send = f.session.SendReinviteResponse
	default:
		t.Fatalf("unexpected answer method %q", method)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := send(ctx, response); err != nil {
		response.Release()
		t.Fatal(err)
	}
}

func recUpdateCombine(offer, metadata string) []byte {
	return []byte("--recording-update\r\n" + recUpdateSDP + "\r\n" + offer +
		"\r\n--recording-update\r\n" + recUpdateMetadata + "\r\n" + metadata + "\r\n--recording-update--\r\n")
}

func recUnchangedDescriptions(t *testing.T, session *recording.Session) {
	t.Helper()
	local, remote := session.Descriptions()
	recRequireDescription(t, local, recAnswer)
	recRequireDescription(t, remote, recOffer)
}

func recRequireNoUpdateEvent[T any](t *testing.T, events <-chan T) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected recording event: %+v", event)
	default:
	}
}

type recUpdateObservation struct {
	cseq    uint32
	method  string
	xml     []byte
	request []byte
	offer   *sdp.SessionDescription
	active  *sdp.SessionDescription
}

func recObserveUpdate(session *invite.Session, event recording.MetadataEvent) recUpdateObservation {
	_, active := session.Descriptions()
	got := recUpdateObservation{cseq: event.CSeq, method: string(event.Method.Token()), xml: bytes.Clone(event.XML), offer: event.Offer, active: active}
	if event.Request != nil {
		got.request = bytes.Clone(event.Request.FrameBytes())
	}
	return got
}

func TestRecordingMetadataOnlyUpdateNotifiesBeforeBodylessResponseAndReplays(t *testing.T) {
	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprintf("verifier-%t", verify), func(t *testing.T) {
			endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
			order := make(chan string, 8)
			accepted := make(chan recUpdateObservation, 4)
			var policy recording.UpdateOptions
			if verify {
				policy.Verify = func(session *invite.Session, event recording.MetadataEvent) (*sipforge.SendContext, error) {
					order <- "verify"
					return nil, nil
				}
			}
			policy.OnAccepted = func(session *invite.Session, event recording.MetadataEvent) {
				order <- "accepted"
				accepted <- recObserveUpdate(session, event)
			}
			_, err := endpoint.RegisterModule(sipforge.Module{Name: "test-recording-update-order",
				TransmitResponse: func(out *sipforge.SendContext) error {
					if recField(out.Message(), "CSeq") == "79 UPDATE" && out.Message().StatusCode() == 200 {
						order <- "transmit"
					}
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			f := recOpenUpdatePeer(t, endpoint, native, policy, invite.SessionOptions{})
			wire := f.request("UPDATE", 79, "metadata-update", recUpdateMetadata, []byte(recUpdateXML))
			f.send(t, wire)
			responseWire, response := f.response(t, "79 UPDATE", 200)
			if body := response.Body(); body != nil && len(body.Bytes()) != 0 {
				t.Fatalf("metadata-only UPDATE received SDP or another body: %q", body.Bytes())
			}
			if verify && recAwait(t, order) != "verify" {
				t.Fatal("notification occurred before successful XML verification")
			}
			if first, second := recAwait(t, order), recAwait(t, order); first != "accepted" || second != "transmit" {
				t.Fatalf("metadata acceptance/write order = %q, %q", first, second)
			}
			got := recAwait(t, accepted)
			if got.cseq != 79 || got.method != "UPDATE" || string(got.xml) != recUpdateXML || !bytes.Equal(got.request, wire) {
				t.Fatalf("accepted UPDATE notification mismatch: method=%q sequence=%d XML=%q", got.method, got.cseq, got.xml)
			}
			recRequireDescription(t, got.active, recOffer)
			recUnchangedDescriptions(t, f.session)

			f.send(t, wire)
			replayWire, _ := f.response(t, "79 UPDATE", 200)
			if !bytes.Equal(replayWire, responseWire) {
				t.Fatal("retransmission changed the bodyless SIP response")
			}
			recRequireNoUpdateEvent(t, order)
			recRequireNoUpdateEvent(t, accepted)

			secondXML := strings.Replace(recUpdateXML, "recording-update-xml-canary", "next-update", 1)
			f.send(t, f.request("UPDATE", 80, "second-metadata-update", recUpdateMetadata, []byte(secondXML)))
			f.response(t, "80 UPDATE", 200)
			if next := recAwait(t, accepted); next.cseq != 80 || string(next.xml) != secondXML || string(got.xml) != recUpdateXML {
				t.Fatal("application-owned previous metadata did not survive the next notification")
			}
		})
	}
}

func TestRecordingCombinedUpdateVerifiesAndPublishesOnlyCommittedMedia(t *testing.T) {
	logs := &recDiagnostics{changed: make(chan struct{}, 1)}
	endpoint, native := recEndpoint(t, sipforge.LoggingConfig{Backend: logs, Output: io.Discard, Level: sipforge.LogDebug})
	verified, accepted := make(chan recUpdateObservation, 8), make(chan recUpdateObservation, 8)
	control := make(chan invite.UpdateEvent, 8)
	f := recOpenUpdatePeer(t, endpoint, native, recording.UpdateOptions{
		RequireLabels: true,
		Verify: func(session *invite.Session, event recording.MetadataEvent) (*sipforge.SendContext, error) {
			verified <- recObserveUpdate(session, event)
			return nil, nil
		},
		OnAccepted: func(session *invite.Session, event recording.MetadataEvent) {
			accepted <- recObserveUpdate(session, event)
		},
	}, invite.SessionOptions{OnUpdate: func(_ *invite.Session, event invite.UpdateEvent) invite.UpdateMode {
		control <- event
		return invite.UpdateManual
	}})

	modification := strings.Replace(recOffer, "4510 6", "4510 7", 1)
	modification = strings.Replace(modification, "40520", "40620", 1)
	answer := strings.Replace(recAnswer, "6259 9", "6259 10", 1)
	lackingLabel := strings.ReplaceAll(modification, "a=label:track-a\r\n", "")
	f.send(t, f.request("UPDATE", 79, "recording-strict-labels", recUpdateMixed, recUpdateCombine(lackingLabel, recUpdateXML)))
	f.response(t, "79 UPDATE", 400)
	recRequireNoUpdateEvent(t, verified)
	recRequireNoUpdateEvent(t, accepted)
	recRequireNoUpdateEvent(t, control)
	recUnchangedDescriptions(t, f.session)

	f.send(t, f.request("UPDATE", 80, "recording-offer-refused", recUpdateMixed, recUpdateCombine(modification, recUpdateXML)))
	if got := recAwait(t, verified); got.cseq != 80 || got.request == nil || string(got.xml) != recUpdateXML {
		t.Fatalf("combined UPDATE verifier event = %+v", got)
	} else {
		recRequireDescription(t, got.offer, modification)
		recRequireDescription(t, got.active, recOffer)
	}
	if got := recAwait(t, control); got.CSeq != 80 {
		t.Fatalf("combined UPDATE offer reached wrong native exchange: %d", got.CSeq)
	}
	f.respond(t, t.Context(), "UPDATE", 488, nil)
	f.response(t, "80 UPDATE", 488)
	recRequireNoUpdateEvent(t, accepted)
	recUnchangedDescriptions(t, f.session)

	f.send(t, f.request("UPDATE", 81, "recording-offer-applied", recUpdateMixed, recUpdateCombine(modification, recUpdateXML)))
	if got := recAwait(t, verified); got.cseq != 81 {
		t.Fatalf("combined UPDATE verifier CSeq = %d, want 81", got.cseq)
	}
	if got := recAwait(t, control); got.CSeq != 81 {
		t.Fatalf("native UPDATE offer CSeq = %d, want 81", got.CSeq)
	}
	recRequireNoUpdateEvent(t, accepted)
	recUnchangedDescriptions(t, f.session)
	trace := sipforge.LogTraceContext{TraceID: "3465a06ec44d44eef1d240dabc2cceb7", SpanID: "7d4265dd8f11fabe", TraceFlags: "01", Valid: true}
	ctx := context.WithValue(t.Context(), recTraceKey{}, trace)
	f.respond(t, ctx, "UPDATE", 200, recDescription(t, answer))
	_, response := f.response(t, "81 UPDATE", 200)
	full, _ := recEntities(t, response)
	recRequireDescription(t, full, answer)
	got := recAwait(t, accepted)
	if got.cseq != 81 || got.method != "UPDATE" || string(got.xml) != recUpdateXML {
		t.Fatalf("accepted UPDATE notification = %+v", got)
	}
	recRequireDescription(t, got.active, modification)
	recAssertUpdateDiagnostics(t, logs, trace, f.callID)

	f.send(t, f.request("UPDATE", 82, "recording-unlabelled-sdp-only", recUpdateSDP, []byte(strings.Replace(lackingLabel, "4510 7", "4510 8", 1))))
	if got := recAwait(t, control); got.CSeq != 82 {
		t.Fatalf("SDP-only UPDATE native offer CSeq = %d, want 82", got.CSeq)
	}
	f.respond(t, t.Context(), "UPDATE", 200, recDescription(t, answer))
	f.response(t, "82 UPDATE", 200)
	recRequireNoUpdateEvent(t, verified)
	recRequireNoUpdateEvent(t, accepted)
}

func recAssertUpdateDiagnostics(t *testing.T, logs *recDiagnostics, trace sipforge.LogTraceContext, callID string) {
	t.Helper()
	deadline := time.NewTimer(recWait)
	defer deadline.Stop()
	secrets := []string{"recording-update-xml-canary", "media-origin-canary", "recording-offer-applied", callID, "<recording"}
	for {
		found := false
		for _, record := range logs.snapshot() {
			if record.text("component") == "transaction" && record.text("operation") == "complete" &&
				record.text("method") == "UPDATE" && record.status() == 200 {
				found = true
				if record.level != sipforge.LogDebug || record.text("trace_id") != trace.TraceID ||
					record.text("span_id") != trace.SpanID || record.text("trace_flags") != trace.TraceFlags {
					t.Fatalf("native UPDATE result lost application trace: %+v", record)
				}
			}
			for _, secret := range secrets {
				if strings.Contains(record.message, secret) {
					t.Fatal("event message disclosed a recording privacy canary")
				}
				for _, field := range record.fields {
					if strings.Contains(field.StringValue(), secret) {
						t.Fatalf("field %s disclosed a recording privacy canary", field.Key())
					}
				}
			}
		}
		if found {
			return
		}
		select {
		case <-logs.changed:
		case <-deadline.C:
			t.Fatal("missing native UPDATE completion diagnostic")
		}
	}
}

func TestRecordingRejectedMetadataUsesApplicationFinalOrFallback(t *testing.T) {
	for _, test := range []struct {
		name, method string
		want         int
		supplied     bool
		invalid      bool
	}{
		{name: "UPDATE application final", method: "UPDATE", want: 403, supplied: true},
		{name: "UPDATE fallback", method: "UPDATE", want: 500},
		{name: "UPDATE unusable application success falls back", method: "UPDATE", want: 500, invalid: true},
		{name: "re-INVITE application final", method: "INVITE", want: 403, supplied: true},
		{name: "re-INVITE fallback", method: "INVITE", want: 500},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
			verified, accepted := make(chan recUpdateObservation, 4), make(chan recUpdateObservation, 4)
			f := recOpenUpdatePeer(t, endpoint, native, recording.UpdateOptions{
				Verify: func(session *invite.Session, event recording.MetadataEvent) (*sipforge.SendContext, error) {
					verified <- recObserveUpdate(session, event)
					var response *sipforge.SendContext
					if test.supplied || test.invalid {
						status := test.want
						if test.invalid {
							status = 202
						}
						var err error
						response, err = endpoint.NewResponse(event.Request, status, "Chosen application disposition")
						if err != nil {
							return nil, err
						}
					}
					return response, errors.New("private-application-rejection-canary")
				},
				OnAccepted: func(session *invite.Session, event recording.MetadataEvent) {
					accepted <- recObserveUpdate(session, event)
				},
			}, invite.SessionOptions{})
			changed := strings.Replace(recOffer, "4510 6", "4510 7", 1)
			wire := f.request(test.method, 79, "recording-refusal", recUpdateMixed, recUpdateCombine(changed, recUpdateXML))
			f.send(t, wire)
			cseq := "79 " + test.method
			first, reply := f.response(t, cseq, test.want)
			if test.supplied && string(reply.ReasonPhrase()) != "Chosen application disposition" {
				t.Fatalf("native verifier discarded application reply: %q", reply.ReasonPhrase())
			}
			got := recAwait(t, verified)
			if got.method != test.method || got.cseq != 79 || got.request == nil || string(got.xml) != recUpdateXML {
				t.Fatalf("wrong rejected recording event: %+v", got)
			}
			recRequireDescription(t, got.offer, changed)
			recRequireNoUpdateEvent(t, accepted)
			recUnchangedDescriptions(t, f.session)
			f.send(t, wire)
			second, _ := f.response(t, cseq, test.want)
			if !bytes.Equal(first, second) {
				t.Fatal("recording policy refusal did not replay the same final response")
			}
			if test.method == "INVITE" {
				f.send(t, f.request("ACK", 79, "recording-refusal", "", nil))
			}
			recRequireNoUpdateEvent(t, verified)
			recRequireNoUpdateEvent(t, accepted)
			recUnchangedDescriptions(t, f.session)
		})
	}
}

func TestRecordingOfferlessReinviteDeliversMetadataOnlyAfterMediaAndSuccess(t *testing.T) {
	for _, reliable := range []bool{false, true} {
		t.Run(fmt.Sprintf("reliable-%t", reliable), func(t *testing.T) {
			endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
			behavior := invite.ReliabilityDisabled
			fields := recUpdateMetadata
			if reliable {
				if err := native.EnableReliableProgress(); err != nil {
					t.Fatal(err)
				}
				behavior = invite.ReliabilityRequired
				fields += "Require: 100rel\r\nSupported: 100rel\r\n"
			}
			verified, accepted := make(chan recUpdateObservation, 4), make(chan recUpdateObservation, 4)
			control := make(chan invite.ReinviteEvent, 4)
			f := recOpenUpdatePeer(t, endpoint, native, recording.UpdateOptions{
				Verify: func(session *invite.Session, event recording.MetadataEvent) (*sipforge.SendContext, error) {
					verified <- recObserveUpdate(session, event)
					return nil, nil
				},
				OnAccepted: func(session *invite.Session, event recording.MetadataEvent) {
					accepted <- recObserveUpdate(session, event)
				},
			}, invite.SessionOptions{
				Reliability: behavior,
				OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
					control <- event
					return invite.ReinviteManual
				},
			})
			wire := f.request("INVITE", 79, "recording-offerless-reinvite", fields, []byte(recUpdateXML))
			f.send(t, wire)
			if got := recAwait(t, verified); got.cseq != 79 || got.offer != nil || string(got.xml) != recUpdateXML {
				t.Fatalf("verification did not recognize metadata-only re-INVITE: %+v", got)
			}
			if got := recAwait(t, control); got.CSeq != 79 || got.Offer != nil {
				t.Fatalf("native re-INVITE has an unexpected offer: %+v", got)
			}
			recRequireNoUpdateEvent(t, accepted)
			recUnchangedDescriptions(t, f.session)
			offer := strings.Replace(recAnswer, "6259 9", "6259 10", 1)
			answer := strings.Replace(recOffer, "4510 6", "4510 7", 1)
			answer = strings.Replace(answer, "m=video 40522", "m=video 0", 1)
			if reliable {
				f.respond(t, t.Context(), "INVITE", 183, recDescription(t, offer))
				_, progress := f.response(t, "79 INVITE", 183)
				got, _ := recEntities(t, progress)
				recRequireDescription(t, got, offer)
				rseq := recField(progress, "RSeq")
				if rseq == "" || recField(progress, "Require") != "100rel" {
					t.Fatal("183 offer was not reliably transmitted")
				}
				recRequireNoUpdateEvent(t, accepted)
				rack := "RAck: " + rseq + " 79 INVITE\r\n"
				f.send(t, f.request("PRACK", 80, "recording-reinvite-prack", rack+recUpdateSDP, []byte(answer)))
				_, acked := f.response(t, "80 PRACK", 200)
				if body := acked.Body(); body != nil && len(body.Bytes()) != 0 {
					t.Fatal("PRACK carrying the answer received another description")
				}
				recRequireNoUpdateEvent(t, accepted)
				f.respond(t, t.Context(), "INVITE", 200, nil)
				_, final := f.response(t, "79 INVITE", 200)
				if body := final.Body(); body != nil && len(body.Bytes()) != 0 {
					t.Fatal("final 2xx redundantly carried SDP after reliable negotiation")
				}
				f.send(t, f.request("ACK", 79, "recording-reinvite-ack", "", nil))
			} else {
				f.respond(t, t.Context(), "INVITE", 200, recDescription(t, offer))
				_, final := f.response(t, "79 INVITE", 200)
				got, _ := recEntities(t, final)
				recRequireDescription(t, got, offer)
				recRequireNoUpdateEvent(t, accepted)
				recUnchangedDescriptions(t, f.session)
				f.send(t, f.request("ACK", 79, "recording-reinvite-ack", recUpdateSDP, []byte(answer)))
			}
			got := recAwait(t, accepted)
			if got.cseq != 79 || got.method != "INVITE" || string(got.xml) != recUpdateXML {
				t.Fatalf("wrong accepted offerless re-INVITE: %+v", got)
			}
			recRequireDescription(t, got.active, answer)
			local, remote := f.session.Descriptions()
			recRequireDescription(t, local, offer)
			recRequireDescription(t, remote, answer)
			recRequireNoUpdateEvent(t, verified)
			recRequireNoUpdateEvent(t, accepted)
		})
	}
}

func TestRecordingUpdateUsesOrdinaryMIMEAndSDPFailures(t *testing.T) {
	endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
	verified, accepted := make(chan recUpdateObservation, 4), make(chan recUpdateObservation, 4)
	f := recOpenUpdatePeer(t, endpoint, native, recording.UpdateOptions{
		Verify: func(session *invite.Session, event recording.MetadataEvent) (*sipforge.SendContext, error) {
			verified <- recObserveUpdate(session, event)
			return nil, nil
		},
		OnAccepted: func(session *invite.Session, event recording.MetadataEvent) {
			accepted <- recObserveUpdate(session, event)
		},
	}, invite.SessionOptions{})
	f.send(t, f.request("UPDATE", 79, "unsupported-recording-mime",
		"Content-Type: application/rs-unsupported\r\nContent-Disposition: recording-session;handling=required\r\n", []byte(recUpdateXML)))
	_, unsupported := f.response(t, "79 UPDATE", 415)
	if !strings.Contains(recField(unsupported, "Accept"), "application/sdp") {
		t.Fatal("unsupported required MIME did not advertise accepted content")
	}
	f.send(t, f.request("UPDATE", 80, "unacceptable-recording-offer", recUpdateMixed, recUpdateCombine("this is not full SDP\r\n", recUpdateXML)))
	f.response(t, "80 UPDATE", 488)
	recRequireNoUpdateEvent(t, verified)
	recRequireNoUpdateEvent(t, accepted)
	recUnchangedDescriptions(t, f.session)
}

func TestRecordingRequireSiprecOnOrdinaryEndpointReceives420(t *testing.T) {
	endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
	transport, peer := recUDP(t, endpoint), recRawPeer(t)
	if endpoint.HasCapability(sip.HeaderSupported, []byte("siprec")) {
		t.Fatal("ordinary endpoint advertised siprec")
	}
	handled := make(chan error, 1)
	_, err := endpoint.RegisterModule(sipforge.Module{Name: "test-ordinary-endpoint-siprec-unsupported",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			verification, err := native.VerifyInvite(in, invite.VerifyOptions{PrepareRejection: true})
			if verification.Response == nil {
				handled <- fmt.Errorf("no prepared recording extension refusal: %w", err)
				return true
			}
			response, _, sendErr := endpoint.SendResponse(t.Context(), verification.Response, in, sipforge.ResponseSendOptions{}, nil)
			if sendErr != nil {
				verification.Response.Release()
			}
			handled <- errors.Join(sendErr, response.Err)
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := &recUpdatePeer{transport: transport, conn: peer}
	f.send(t, recInviteWire(transport.LocalAddr().String(), peer.LocalAddr().String(), ">;+sip.src",
		"Require: siprec\r\n"+recUpdateSDP, []byte(recOffer)))
	_, response := f.response(t, "78 INVITE", 420)
	if err := recAwait(t, handled); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(recField(response, "Unsupported"), "siprec") {
		t.Fatalf("420 returned Unsupported: %q, want siprec", recField(response, "Unsupported"))
	}
}

func TestRecordingSnapshotRequestResponseAndAppManagedBaselineAreSeparate(t *testing.T) {
	endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
	accepted := make(chan recUpdateObservation, 4)
	baselineWritten, requestCompleted := make(chan struct{}, 1), make(chan struct{}, 1)
	f := recOpenUpdatePeer(t, endpoint, native, recording.UpdateOptions{
		OnAccepted: func(session *invite.Session, event recording.MetadataEvent) {
			accepted <- recObserveUpdate(session, event)
		},
	}, invite.SessionOptions{OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
		info := tx.Info()
		if string(info.Method.Token()) != "UPDATE" || event.StatusCode != 200 {
			return
		}
		if info.Role == sipforge.TransactionServer && info.CSeq == 79 && event.Kind == sipforge.TransactionTransmit {
			baselineWritten <- struct{}{}
		}
		if info.Role == sipforge.TransactionClient && event.Kind == sipforge.TransactionReceive {
			requestCompleted <- struct{}{}
		}
	}})

	streamXML := func(id, sessionID, mode string) string {
		return `<?xml version="1.0" encoding="UTF-8"?><recording xmlns="urn:ietf:params:xml:ns:recording:1">` +
			"<datamode>" + mode + "</datamode>" + `<stream stream_id="` + id + `" session_id="` + sessionID + `"/></recording>`
	}
	application := make(map[string]string)
	apply := func(got recUpdateObservation, cseq uint32, want recording.MetadataMode) {
		t.Helper()
		if got.cseq != cseq || got.method != "UPDATE" {
			t.Fatalf("snapshot indication method=%q sequence=%d, want UPDATE %d", got.method, got.cseq, cseq)
		}
		document, err := recording.ParseMetadata(got.xml)
		if err != nil || document.Mode != want || len(document.Streams) != 1 {
			t.Fatalf("snapshot mode/content = %+v, %v", document, err)
		}
		if document.Mode == recording.MetadataComplete {
			clear(application)
		} else if len(application) == 0 {
			t.Fatal("partial recording update preceded a complete baseline")
		}
		for _, stream := range document.Streams {
			application[stream.ID] = stream.SessionID
		}
	}

	// Establishment deferred metadata. The first independent UPDATE
	// supplies the application's initial complete baseline.
	initial := streamXML("YQ==", "cw==", "complete")
	f.send(t, f.request("UPDATE", 79, "recording-initial-baseline", recUpdateMetadata, []byte(initial)))
	f.response(t, "79 UPDATE", 200)
	apply(recAwait(t, accepted), 79, recording.MetadataComplete)
	recAwait(t, baselineWritten)
	if application["YQ=="] != "cw==" || len(application) != 1 {
		t.Fatalf("application baseline was not established: %+v", application)
	}

	const reason = "restore metadata after <receiver restart>"
	request, err := f.session.PrepareSnapshotRequest(reason)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendUpdate(t.Context(), request, invite.UpdateOptions{}); err != nil {
		request.Release()
		t.Fatal(err)
	}
	snapshotRequest := recPeerMessage(t, f.conn, false)
	if string(snapshotRequest.Method().Token()) != "UPDATE" || recField(snapshotRequest, "Call-ID") != f.callID ||
		!strings.HasSuffix(recField(snapshotRequest, "Contact"), ">;+sip.srs") {
		t.Fatal("snapshot request did not use an in-dialog UPDATE with the SRS marker")
	}
	description, document := recEntities(t, snapshotRequest)
	if value, err := recording.ParseSnapshotRequest(document); description != nil || err != nil || value != reason {
		t.Fatalf("wire snapshot request SDP=%t, reason=%q, error=%v", description != nil, value, err)
	}
	reply := fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\n"+
		"Call-ID: %s\r\nCSeq: %s\r\nContact: <%s>;+sip.src\r\nContent-Length: 0\r\n\r\n",
		recField(snapshotRequest, "Via"), recField(snapshotRequest, "From"), recField(snapshotRequest, "To"),
		f.callID, recField(snapshotRequest, "CSeq"), f.ownContact)
	f.send(t, reply)
	recAwait(t, requestCompleted)
	recRequireNoUpdateEvent(t, accepted)
	recPeerMessage(t, f.conn, true)

	// A later application action supplies the requested baseline and then
	// a partial update. The original snapshot request's 200 did neither.
	restored := streamXML("Yg==", "dA==", "complete")
	f.send(t, f.request("UPDATE", 80, "recording-restored-baseline", recUpdateMetadata, []byte(restored)))
	f.response(t, "80 UPDATE", 200)
	apply(recAwait(t, accepted), 80, recording.MetadataComplete)
	partial := streamXML("Yw==", "dQ==", "partial")
	f.send(t, f.request("UPDATE", 81, "recording-partial-after-restore", recUpdateMetadata, []byte(partial)))
	f.response(t, "81 UPDATE", 200)
	apply(recAwait(t, accepted), 81, recording.MetadataPartial)
	if len(application) != 2 || application["Yg=="] != "dA==" || application["Yw=="] != "dQ==" {
		t.Fatalf("application applied the partial update against the wrong baseline: %+v", application)
	}
	recUnchangedDescriptions(t, f.session)
}

func TestRecordingSDPOnlyReinviteBypassesMetadataPolicy(t *testing.T) {
	endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
	controls := make(chan invite.ReinviteEvent, 4)
	metadata := make(chan string, 4)
	f := recOpenUpdatePeer(t, endpoint, native, recording.UpdateOptions{
		RequireLabels: true,
		Verify: func(_ *invite.Session, _ recording.MetadataEvent) (*sipforge.SendContext, error) {
			metadata <- "verified"
			return nil, nil
		},
		OnAccepted: func(_ *invite.Session, _ recording.MetadataEvent) { metadata <- "accepted" },
	}, invite.SessionOptions{OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
		controls <- event
		return invite.ReinviteManual
	}})
	changed := strings.Replace(recOffer, "4510 6", "4510 7", 1)
	changed = strings.ReplaceAll(changed, "a=label:track-a\r\n", "")
	f.send(t, f.request("INVITE", 79, "recording-unlabelled-sdp-only", recUpdateSDP, []byte(changed)))
	negotiating := recAwait(t, controls)
	if negotiating.CSeq != 79 {
		t.Fatalf("SDP-only re-INVITE native CSeq = %d, want 79", negotiating.CSeq)
	}
	recRequireDescription(t, negotiating.Offer, changed)
	f.respond(t, t.Context(), "INVITE", 200, recDescription(t, recAnswer))
	_, response := f.response(t, "79 INVITE", 200)
	answer, xml := recEntities(t, response)
	recRequireDescription(t, answer, recAnswer)
	if len(xml) != 0 {
		t.Fatal("ordinary re-INVITE answer unexpectedly contained metadata")
	}
	f.send(t, f.request("ACK", 79, "recording-unlabelled-sdp-ack", "", nil))
	// A later in-dialog UPDATE serves as the receive barrier for the ACK.
	f.send(t, f.request("UPDATE", 80, "recording-sdp-only-barrier", "", nil))
	f.response(t, "80 UPDATE", 200)
	recRequireNoUpdateEvent(t, metadata)
	_, active := f.session.Descriptions()
	recRequireDescription(t, active, changed)
}

func TestRecordingOutgoingUpdatesKeepRoleAndCountedMetadataAfterHooks(t *testing.T) {
	for _, method := range []string{"UPDATE", "INVITE"} {
		t.Run(method, func(t *testing.T) {
			endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
			transport, peer := recUDP(t, endpoint), recRawPeer(t)
			remoteAddr := peer.LocalAddr().(*net.UDPAddr).AddrPort()
			remote, local := "sip:srs@"+remoteAddr.String(), "sip:src@"+transport.LocalAddr().String()
			service, err := recording.Register(native, recording.VerifyOptions{})
			if err != nil {
				t.Fatal(err)
			}
			states := make(chan invite.StateEvent, 8)
			session, err := service.NewClient(recording.SRC, sipforge.ClientDialogOptions{
				LocalText: []byte("<" + local + ">"), RemoteText: []byte("<" + remote + ">"),
			}, invite.SessionOptions{OnState: func(_ *invite.Session, state invite.StateEvent) { states <- state }})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Release()
			active := recDescription(t, recSDPHead)
			out, err := session.PrepareInvite(active, nil)
			if err != nil {
				t.Fatal(err)
			}
			result, pending, err := session.SendInvite(t.Context(), out, transport, remoteAddr, invite.ClientSendOptions{})
			if err != nil {
				out.Release()
			}
			if err != nil || pending || result.Err != nil {
				t.Fatalf("establish SRC sender state: %+v, %t, %v", result, pending, err)
			}
			initial := recPeerMessage(t, peer, false)
			reply := fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s;tag=wire-srs\r\n"+
				"Call-ID: %s\r\nCSeq: %s\r\nContact: <%s>;+sip.srs\r\nAllow: INVITE, ACK, UPDATE, BYE\r\n"+
				"%sContent-Length: %d\r\n\r\n%s",
				recField(initial, "Via"), recField(initial, "From"), recField(initial, "To"), recField(initial, "Call-ID"),
				recField(initial, "CSeq"), remote, recUpdateSDP, len(recSDPHead), recSDPHead)
			if _, err := peer.WriteToUDPAddrPort(reply, transport.LocalAddr()); err != nil {
				t.Fatal(err)
			}
			if ack := recPeerMessage(t, peer, false); ack.Method().Kind() != sip.MethodAck {
				t.Fatalf("expected initial ACK, got %s", ack.Method().Token())
			}
			for recAwait(t, states).State != invite.Confirmed {
			}

			metadata := []byte("<application-owned-update/>")
			replacement := []byte("<unapproved-hook-edit/>")
			var prepare func(*sdp.SessionDescription, []byte) (*sipforge.SendContext, error)
			var send func(*sipforge.SendContext) error
			switch method {
			case "UPDATE":
				prepare = session.PrepareRecordingUpdate
				send = func(out *sipforge.SendContext) error {
					return session.SendUpdate(t.Context(), out, invite.UpdateOptions{})
				}
			case "INVITE":
				prepare = session.PrepareRecordingReinvite
				send = func(out *sipforge.SendContext) error {
					return session.SendReinvite(t.Context(), out, invite.ReinviteOptions{})
				}
			}
			edited := make(chan error, 2)
			var editEnabled atomic.Bool
			editEnabled.Store(true)
			_, err = endpoint.RegisterModule(sipforge.Module{Name: "test-recording-update-snapshot-wire-guard",
				TransmitRequest: func(out *sipforge.SendContext) error {
					if !editEnabled.Load() || string(out.Message().Method().Token()) != method {
						return nil
					}
					err := recording.SetBody(out.Message(), active, replacement)
					edited <- err
					return err
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			out, err = prepare(active, metadata)
			if err != nil {
				t.Fatal(err)
			}
			sendErr := send(out)
			if err := recAwait(t, edited); err != nil {
				t.Fatalf("late editing fixture failed before the SIPREC guard: %v", err)
			}
			if sendErr == nil || out.Message() == nil {
				t.Fatalf("native %s admitted tampered metadata: %v", method, sendErr)
			}
			out.Release()
			recPeerMessage(t, peer, true)
			editEnabled.Store(false)

			out, err = prepare(active, metadata)
			if err != nil {
				t.Fatal(err)
			}
			if err := send(out); err != nil {
				out.Release()
				t.Fatal(err)
			}
			emitted := recPeerMessage(t, peer, false)
			if string(emitted.Method().Token()) != method || recField(emitted, "Call-ID") != recField(initial, "Call-ID") ||
				!strings.HasSuffix(recField(emitted, "Contact"), ">;+sip.src") {
				t.Fatalf("recording follow-up diverged from established dialog: contact=%q CSeq=%q", recField(emitted, "Contact"), recField(emitted, "CSeq"))
			}
			description, xml := recEntities(t, emitted)
			recRequireDescription(t, description, recSDPHead)
			if !bytes.Equal(xml, metadata) {
				t.Fatal("late edits affected the eventually sent recording metadata")
			}
		})
	}
}

func TestRecordingOptionalMetadataOnOrdinaryDialogStaysOutsideProfile(t *testing.T) {
	endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
	callbacks := make(chan string, 4)
	_, err := recording.Register(native, recording.VerifyOptions{Updates: recording.UpdateOptions{
		Verify: func(_ *invite.Session, _ recording.MetadataEvent) (*sipforge.SendContext, error) {
			callbacks <- "verify"
			return nil, nil
		},
		OnAccepted: func(_ *invite.Session, _ recording.MetadataEvent) { callbacks <- "accepted" },
	}})
	if err != nil {
		t.Fatal(err)
	}
	f := &recUpdatePeer{transport: recUDP(t, endpoint), conn: recRawPeer(t)}
	f.target = "sip:ordinary@" + f.transport.LocalAddr().String()
	f.ownContact = "sip:peer@" + f.conn.LocalAddr().String()
	type admission struct {
		session *invite.Session
		err     error
	}
	admitted := make(chan admission, 1)
	states := make(chan invite.StateEvent, 8)
	_, err = endpoint.RegisterModule(sipforge.Module{Name: "test-ordinary-update-admission",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodInvite {
				return false
			}
			session, err := native.NewServer(in, invite.ServerOptions{
				Dialog:         sipforge.ServerDialogOptions{ContactText: []byte("<" + f.target + ">")},
				SessionOptions: invite.SessionOptions{OnState: func(_ *invite.Session, state invite.StateEvent) { states <- state }},
			})
			admitted <- admission{session, err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, recInviteWire(f.transport.LocalAddr().String(), f.conn.LocalAddr().String(), ">", recUpdateSDP, []byte(recOffer)))
	got := recAwait(t, admitted)
	if got.err != nil || got.session == nil {
		t.Fatalf("ordinary INVITE did not adopt a native session: %v", got.err)
	}
	defer got.session.Release()
	response, err := got.session.PrepareResponse(200, "", recDescription(t, recAnswer))
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := got.session.SendResponse(t.Context(), response)
	if err != nil {
		response.Release()
	}
	if err != nil || pending || result.Err != nil {
		t.Fatalf("ordinary INVITE response: %+v, %t, %v", result, pending, err)
	}
	_, initial := f.response(t, "78 INVITE", 200)
	f.from, f.to, f.callID = recField(initial, "From"), recField(initial, "To"), recField(initial, "Call-ID")
	f.send(t, f.request("ACK", 78, "ordinary-initial-ack", "", nil))
	for recAwait(t, states).State != invite.Confirmed {
	}
	const optional = "Content-Type: application/rs-metadata+xml\r\nContent-Disposition: recording-session;handling=optional\r\n"
	wire := f.request("UPDATE", 79, "ordinary-optional-recording-entity", optional, []byte(recUpdateXML))
	wire = bytes.Replace(wire, []byte(">;+sip.src\r\n"), []byte(">\r\n"), 1)
	if xml, present, err := recording.FindMetadata(recParse(t, wire), false); err != nil || !present || string(xml) != recUpdateXML {
		t.Fatalf("optional metadata was not independently discoverable: %t, %v", present, err)
	}
	f.send(t, wire)
	_, refresh := f.response(t, "79 UPDATE", 200)
	if body := refresh.Body(); body != nil && len(body.Bytes()) != 0 {
		t.Fatal("ordinary UPDATE echoed optional recording content")
	}
	recRequireNoUpdateEvent(t, callbacks)
	local, remote := got.session.Descriptions()
	recRequireDescription(t, local, recAnswer)
	recRequireDescription(t, remote, recOffer)
}
