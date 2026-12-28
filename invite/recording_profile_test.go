package invite_test

import (
	"errors"
	"testing"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

func TestInitialInviteRecordingMetadataOptIn(t *testing.T) {
	const (
		required    = "Require: SiPrEc\r\n"
		current     = "Content-Type: application/RS-METADATA+XML\r\n"
		legacy      = "Content-Type: application/rs-metadata\r\n"
		disposition = "Content-Disposition: Recording-Session\r\n"
	)
	var xml = []byte(`<?xml version="1.0" encoding="UTF-8"?><recording xmlns="urn:ietf:params:xml:ns:recording:1"/>`)
	description := mimeFixture{headers: sdpField, content: []byte(fullDescription)}
	zeroMedia := mimeFixture{headers: sdpField, content: []byte(zeroMediaDescription)}
	metadata := func(fields string) mimeFixture { return mimeFixture{headers: fields, content: xml} }
	for _, candidate := range []struct {
		name   string
		policy invite.RecordingMetadataPolicy
		fields string
		body   []byte
		offer  string
		status int
	}{
		{"native default rejects required metadata entity", invite.RecordingMetadataDisabled, required + outerMixedField, mixedFixture("outer", description, metadata(current+disposition)), "", 415},
		{"corrected metadata first", invite.RecordingMetadataCurrent, required + outerMixedField, mixedFixture("outer", metadata(current+disposition), description), fullDescription, 0},
		{"legacy enabled with zero media SDP first", invite.RecordingMetadataLegacy, required + outerMixedField, mixedFixture("outer", zeroMedia, metadata(legacy+disposition)), zeroMediaDescription, 0},
		{"legacy rejected by current policy", invite.RecordingMetadataCurrent, required + outerMixedField, mixedFixture("outer", description, metadata(legacy+disposition)), "", 415},
		{"similarly named option does not enable metadata", invite.RecordingMetadataCurrent, "Require: x-siprec\r\n" + outerMixedField, mixedFixture("outer", description, metadata(current+disposition)), "", 415},
		{"Supported does not replace Require", invite.RecordingMetadataCurrent, "Supported: siprec\r\n" + outerMixedField, mixedFixture("outer", description, metadata(current+disposition)), "", 415},
		{"metadata without disposition remains unsupported", invite.RecordingMetadataCurrent, required + outerMixedField, mixedFixture("outer", description, metadata(current)), "", 415},
		{"disposition does not use Unicode folding", invite.RecordingMetadataCurrent, required + current + "Content-Disposition: Recordİng-Session\r\n", xml, "", 415},
		{"metadata retains encoding validation", invite.RecordingMetadataCurrent, required + outerMixedField, mixedFixture("outer", description, metadata(current+disposition+"Content-Encoding: gzip\r\n")), "", 415},
		{"metadata does not relax ambiguity checks", invite.RecordingMetadataCurrent, required + outerMixedField, mixedFixture("outer", description, metadata(current+disposition), description), "", 400},
		{"metadata alone is not SDP", invite.RecordingMetadataCurrent, required + current + disposition, xml, "", 0},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
			transport, peer := sessionUDP(t, endpoint)
			type outcome struct {
				verification invite.Verification
				verifyErr    error
				session      *invite.Session
				serverErr    error
			}
			results := make(chan outcome, 1)
			offers := make(chan *sdp.SessionDescription, 1)
			address := transport.LocalAddr().String()
			_, err := endpoint.RegisterModule(sipforge.Module{
				Name: "native-invitation-recording-profile-test",
				ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
					supported := []string{"x-siprec"}
					if candidate.policy == invite.RecordingMetadataDisabled {
						// Declare the option independently to isolate the ordinary
						// content rejection from option negotiation.
						supported = append(supported, "siprec")
					}
					verification, verifyErr := service.VerifyInvite(in, invite.VerifyOptions{
						SupportedOptions: supported, RecordingMetadata: candidate.policy, PrepareRejection: true,
					})
					session, serverErr := service.NewServer(in, invite.ServerOptions{
						SessionOptions: invite.SessionOptions{
							OnOffer: func(_ *invite.Session, offer *sdp.SessionDescription) { offers <- offer },
						},
						Dialog:            sipforge.ServerDialogOptions{ContactText: []byte("<sip:callee@" + address + ">")},
						RecordingMetadata: candidate.policy,
					})
					results <- outcome{verification, verifyErr, session, serverErr}
					return true
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			sentBy := sessionPeerAddress(peer).String()
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireInvite("sip:callee@"+address, "sip:caller@"+sentBy, sentBy, "UDP", candidate.fields, candidate.body))
			got := sessionEvent(t, results)
			defer got.verification.Response.Release()
			if got.session != nil {
				defer got.session.Release()
			}
			if candidate.status != 0 {
				if got.verifyErr == nil || got.verification.Response.Message().StatusCode() != candidate.status || got.verification.Offer != nil ||
					!errors.Is(got.serverErr, invite.ErrInvalidDescription) || got.session != nil {
					t.Fatalf("expected rejection %d, received verify %v and server %v", candidate.status, got.verifyErr, got.serverErr)
				}
				return
			}
			if got.verifyErr != nil || got.verification.Response != nil || got.serverErr != nil || got.session == nil || got.session.Info().State != invite.Null {
				t.Fatalf("expected verified initial server session, received verify %v and server %v", got.verifyErr, got.serverErr)
			}
			if candidate.offer == "" {
				if got.verification.Offer != nil {
					t.Fatal("metadata was returned as an SDP offer")
				}
				sessionNoEvent(t, offers)
				return
			}
			requireDescription(t, got.verification.Offer, []byte(candidate.offer))
			requireDescription(t, sessionEvent(t, offers), []byte(candidate.offer))
		})
	}
}
