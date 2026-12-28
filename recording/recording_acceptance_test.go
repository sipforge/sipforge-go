package recording_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/netip"
	"os"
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

const recWait = 3 * time.Second

var recLoopback = netip.MustParseAddrPort("127.0.0.1:0")

const recSDPHead = "v=0\r\no=media-origin-canary 4510 6 IN IP4 192.0.2.72\r\ns=Recording fixture\r\nc=IN IP4 192.0.2.72\r\nt=0 0\r\n"
const recOffer = recSDPHead +
	"m=audio 40520 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=sendonly\r\na=label:track-a\r\n" +
	"m=video 40522 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=sendonly\r\na=label:track-b\r\n"
const recAnswer = "v=0\r\no=answering 6259 9 IN IP4 192.0.2.81\r\ns=Recording answer\r\nc=IN IP4 192.0.2.81\r\nt=0 0\r\n" +
	"m=audio 41002 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=recvonly\r\n" +
	"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=inactive\r\n"
const recMetadata = `<?xml version="1.0" encoding="UTF-8"?><recording xmlns="urn:ietf:params:xml:ns:recording:1"><stream stream_id="Yg=="><label>track-b</label></stream><stream stream_id="YQ=="><label>track-a</label></stream></recording>`

func recAwait[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(recWait):
		t.Fatalf("timed out waiting for %T", events)
		var zero T
		return zero
	}
}

func recEndpoint(t *testing.T, logs sipforge.LoggingConfig) (*sipforge.Endpoint, *invite.Service) {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true,
		TransactionTimers:  sipforge.TransactionTimers{T1: 2 * time.Second},
		Logging:            logs,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	service, err := invite.NewService(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	return endpoint, service
}

func recUDP(t *testing.T, endpoint *sipforge.Endpoint) *sipforge.Transport {
	t.Helper()
	transport, err := endpoint.StartUDP(recLoopback, sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	return transport
}

func recParse(t *testing.T, wire []byte) *sip.Message {
	t.Helper()
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatalf("parse SIP: %v", err)
	}
	return message
}

func recDescription(t *testing.T, text string) *sdp.SessionDescription {
	t.Helper()
	var result sdp.SessionDescription
	if err := result.Unmarshal([]byte(text)); err != nil {
		t.Fatalf("Pion parse full description: %v", err)
	}
	return &result
}

func recField(message *sip.Message, name string) string {
	_, field, _ := message.FindHeaderByName([]byte(name), nil, 0)
	return string(field.Value())
}

func recInviteWire(address, peer, contactSuffix, fields string, body []byte) []byte {
	return fmt.Appendf(nil, "INVITE sip:recording-target@%s SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP %s;branch=z9hG4bK-recording-fixture;rport\r\n"+
		"From: <sip:calling-party@example.test>;tag=rec-origin\r\nTo: <sip:recording-target@example.test>\r\n"+
		"Call-ID: independent-verification@example.test\r\nCSeq: 78 INVITE\r\nMax-Forwards: 70\r\n"+
		"Contact: <sip:calling-party@%s%s\r\n%sContent-Length: %d\r\n\r\n%s",
		address, peer, peer, contactSuffix, fields, len(body), body)
}

func recMixedBody(metadataFirst bool, contentType string, metadata []byte) []byte {
	sdpPart := "Content-Type: application/sdp\r\n\r\n" + recOffer
	xmlPart := "Content-Type: " + contentType + "\r\n\r\n" + string(metadata)
	if metadataFirst {
		sdpPart, xmlPart = xmlPart, sdpPart
	}
	return []byte("--rec-check\r\n" + sdpPart + "\r\n--rec-check\r\n" + xmlPart + "\r\n--rec-check--\r\n")
}

func TestRecordingRecognitionRequiresExactBareContactRole(t *testing.T) {
	for _, test := range []struct {
		name, contact, require string
		src, srs               bool
	}{
		{name: "SRC", contact: ">;+SIP.SRC", require: "Require: other, SIPREC\r\n", src: true},
		{name: "SRS", contact: ">;+sip.srs", require: "Require: SIPREC\r\n", srs: true},
		{name: "missing Require", contact: ">;+sip.src"},
		{name: "not exact Require", contact: ">;+sip.src", require: "Require: siprec-extension\r\n"},
		{name: "not exact Contact", contact: ">;+sip.src.extra", require: "Require: siprec\r\n"},
		{name: "role inside URI", contact: ";+sip.src>", require: "Require: siprec\r\n"},
		{name: "valued role", contact: ">;+sip.src=true", require: "Require: siprec\r\n"},
		{name: "ambiguous roles", contact: ">;+sip.src;+sip.srs", require: "Require: siprec\r\n"},
		{name: "only Require", contact: ">", require: "Require: siprec\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := recInviteWire("127.0.0.1:5071", "127.0.0.1:5072", test.contact, test.require, nil)
			message := recParse(t, wire)
			if got := recording.RecognizeInvitation(message, recording.SRC); got != test.src {
				t.Errorf("SRC recognition = %t, want %t", got, test.src)
			}
			if got := recording.RecognizeInvitation(message, recording.SRS); got != test.srs {
				t.Errorf("SRS recognition = %t, want %t", got, test.srs)
			}
		})
	}
}

func TestRecordingVerifySRCPoliciesPrepareButDoNotSendRefusal(t *testing.T) {
	const require = "Require: SIPREC\r\n"
	const description = "Content-Type: application/sdp\r\n"
	const mixed = "Content-Type: multipart/mixed;boundary=rec-check\r\n"
	lackingLabel := []byte(strings.ReplaceAll(recOffer, "a=label:track-b\r\n", ""))
	for _, test := range []struct {
		name, contact, fields      string
		body                       []byte
		policy                     recording.VerifyOptions
		classified, offer, refused bool
	}{
		{name: "ordinary optional", contact: ">"},
		{name: "ordinary required", contact: ">", policy: recording.VerifyOptions{RequireRecording: true}, refused: true},
		{name: "mixed-case SRC full offer", contact: ">;+SIP.SRC", fields: require + description, body: []byte(recOffer), classified: true, offer: true},
		{name: "classified without offer", contact: ">;+sip.src", fields: require + "Content-Type: application/rs-metadata+xml\r\n", body: []byte(recMetadata), classified: true, refused: true},
		{name: "optional labels", contact: ">;+sip.src", fields: require + description, body: lackingLabel, classified: true, offer: true},
		{name: "strict labels", contact: ">;+sip.src", fields: require + description, body: lackingLabel, policy: recording.VerifyOptions{RequireLabels: true}, classified: true, refused: true},
		{name: "strict metadata independent", contact: ">;+sip.src", fields: require + description, body: []byte(recOffer), policy: recording.VerifyOptions{RequireMetadata: true}, classified: true, refused: true},
		{name: "combined strict policies", contact: ">;+sip.src", fields: require + mixed, body: recMixedBody(true, "Application/RS-Metadata+XML", []byte(recMetadata)), policy: recording.VerifyOptions{RequireLabels: true, RequireMetadata: true}, classified: true, offer: true},
		{name: "legacy strict by default", contact: ">;+sip.src", fields: require + mixed, body: recMixedBody(false, "application/rs-metadata", []byte(recMetadata)), policy: recording.VerifyOptions{RequireMetadata: true}, classified: true, refused: true},
		{name: "legacy explicit compatibility", contact: ">;+sip.src", fields: require + mixed, body: recMixedBody(false, "application/rs-metadata", []byte(recMetadata)), policy: recording.VerifyOptions{RequireMetadata: true, AllowLegacyMetadata: true}, classified: true, offer: true},
		{name: "full zero-media offer", contact: ">;+sip.src", fields: require + description, body: []byte(recSDPHead), policy: recording.VerifyOptions{RequireLabels: true}, classified: true, offer: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, sessions := recEndpoint(t, sipforge.LoggingConfig{})
			if endpoint.HasCapability(sip.HeaderSupported, []byte("siprec")) {
				t.Fatal("siprec advertised before activation")
			}
			service, err := recording.Register(sessions, test.policy)
			if err != nil {
				t.Fatal(err)
			}
			if !endpoint.HasCapability(sip.HeaderSupported, []byte("siprec")) {
				t.Fatal("enabled service did not advertise siprec")
			}
			transport := recUDP(t, endpoint)
			peer, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(recLoopback))
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			type result struct {
				verify   recording.Verification
				err      error
				in       *sipforge.ReceiveContext
				cloneErr error
			}
			seen := make(chan result, 2)
			_, err = endpoint.RegisterModule(sipforge.Module{Name: "recording-test-verifier", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
				verify, err := service.VerifySRC(in)
				owned, cloneErr := in.Clone()
				seen <- result{verify: verify, err: err, in: owned, cloneErr: cloneErr}
				return true
			}})
			if err != nil {
				t.Fatal(err)
			}
			wire := recInviteWire(transport.LocalAddr().String(), peer.LocalAddr().String(), test.contact, test.fields, test.body)
			if _, err := peer.WriteToUDPAddrPort(wire, transport.LocalAddr()); err != nil {
				t.Fatal(err)
			}
			got := recAwait(t, seen)
			if got.cloneErr != nil {
				t.Fatal(got.cloneErr)
			}
			defer got.in.Release()
			out := got.verify.Response
			defer func() {
				if out != nil {
					out.Release()
				}
			}()
			if got.verify.Classified != test.classified || (got.verify.Offer != nil) != test.offer || (out != nil) != test.refused || (got.err != nil) != test.refused {
				t.Fatalf("verification classified=%t offer=%t response=%t error=%v", got.verify.Classified, got.verify.Offer != nil, out != nil, got.err)
			}
			var received [1024]byte
			if err := peer.SetReadDeadline(time.Now().Add(25 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if n, _, err := peer.ReadFromUDPAddrPort(received[:]); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("verification itself wrote %d bytes, error %v", n, err)
			}
			if out == nil {
				return
			}
			if got := out.Message().StatusCode(); got != 400 {
				t.Fatalf("prepared refusal status = %d, want 400", got)
			}
			sent, pending, err := endpoint.SendResponse(t.Context(), out, got.in, sipforge.ResponseSendOptions{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			out = nil
			if pending || sent.Err != nil {
				t.Fatalf("send prepared denial: %+v, %t", sent, pending)
			}
			if err := peer.SetReadDeadline(time.Now().Add(recWait)); err != nil {
				t.Fatal(err)
			}
			n, _, err := peer.ReadFromUDPAddrPort(received[:])
			if err != nil {
				t.Fatal(err)
			}
			if response := recParse(t, received[:n]); response.StatusCode() != 400 || recField(response, "Call-ID") != "independent-verification@example.test" {
				t.Fatalf("on-wire refusal status = %d, Call-ID = %q", response.StatusCode(), recField(response, "Call-ID"))
			}
		})
	}
}

func TestRecordingMetadataCompositionAndCountedDiscovery(t *testing.T) {
	const testAddress = "127.0.0.1:5091"
	const counted = "<ill-formed-app-owned>\x00tail \r\n"
	for _, test := range []struct {
		name, field     string
		body            []byte
		legacy, present bool
	}{
		{name: "corrected type and no disposition", field: "Application/RS-Metadata+XML", body: []byte(counted), present: true},
		{name: "legacy default unavailable", field: "application/rs-metadata", body: []byte(counted)},
		{name: "legacy explicit", field: "application/rs-metadata", body: []byte(counted), legacy: true, present: true},
		{name: "XML before SDP", field: "multipart/mixed;boundary=rec-check", body: recMixedBody(true, "Application/RS-Metadata+XML", []byte(counted)), present: true},
		{name: "SDP before XML", field: "multipart/mixed;boundary=rec-check", body: recMixedBody(false, "application/rs-metadata+xml", []byte(counted)), present: true},
		{name: "exact type only", field: "application/rs-metadata+xml-backup", body: []byte(counted)},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := recParse(t, recInviteWire(testAddress, testAddress, ">", "Content-Type: "+test.field+"\r\n", test.body))
			value, present, err := recording.FindMetadata(message, test.legacy)
			if err != nil || present != test.present || present && string(value) != counted {
				t.Fatalf("metadata discovery = %q, %t, %v", value, present, err)
			}
			if recording.RecognizeInvitation(message, recording.SRC) {
				t.Fatal("metadata discovery classified an ordinary INVITE as recording")
			}
		})
	}

	method, err := sip.NewMethod([]byte("INVITE"))
	if err != nil {
		t.Fatal(err)
	}
	target, err := sip.ParseURI([]byte("sip:receiver@example.test"), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, withSDP := range []bool{false, true} {
		message, err := sip.NewRequest(method, target)
		if err != nil {
			t.Fatal(err)
		}
		var description *sdp.SessionDescription
		if withSDP {
			description = recDescription(t, recOffer)
		}
		payload := []byte(recMetadata)
		if err := recording.SetBody(message, description, payload); err != nil {
			t.Fatal(err)
		}
		clear(payload)
		var encoded [8192]byte
		n, err := message.WriteToBuffer(encoded[:])
		if err != nil {
			t.Fatal(err)
		}
		parsed := recParse(t, encoded[:n])
		offer, metadata := recEntities(t, parsed)
		if string(metadata) != recMetadata || withSDP != (offer != nil) {
			t.Fatalf("composed message offer=%t metadata=%q", offer != nil, metadata)
		}
		if withSDP {
			recRequireDescription(t, offer, recOffer)
			recRequireLabels(t, offer, metadata)
		}
	}
}

func recRequireLabels(t *testing.T, offer *sdp.SessionDescription, metadata []byte) {
	t.Helper()
	labels, err := recording.MediaLabels(offer)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Streams []struct {
			ID    string `xml:"stream_id,attr"`
			Label string `xml:"label"`
		} `xml:"stream"`
	}
	if err := xml.Unmarshal(metadata, &document); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"YQ==": "audio", "Yg==": "video"}
	if len(document.Streams) != len(want) || len(labels) != len(want) {
		t.Fatalf("metadata streams = %+v, media labels = %+v", document.Streams, labels)
	}
	for _, stream := range document.Streams {
		index, ok := labels[stream.Label]
		if !ok || index >= len(offer.MediaDescriptions) || index < 0 || offer.MediaDescriptions[index].MediaName.Media != want[stream.ID] {
			t.Fatalf("stream %q label %q did not associate with %q", stream.ID, stream.Label, want[stream.ID])
		}
	}
}

func TestRecordingOfferChangesKeepEstablishedStreamPositions(t *testing.T) {
	previous := recDescription(t, recOffer)
	paused := strings.Replace(recOffer, "a=sendonly\r\n", "a=inactive\r\n", 1)
	removed := strings.Replace(recOffer, "m=video 40522", "m=video 0", 1)
	if err := recording.ValidateSRSAnswer(previous, recDescription(t, recAnswer)); err != nil {
		t.Fatalf("reject correctly positioned receive-only answer with no echoed labels: %v", err)
	}
	for _, test := range []struct{ name, answer string }{
		{"send direction", strings.Replace(recAnswer, "a=recvonly", "a=sendonly", 1)},
		{"removed section omitted", strings.Split(recAnswer, "m=video")[0]},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := recording.ValidateSRSAnswer(previous, recDescription(t, test.answer)); err == nil {
				t.Fatal("accepted invalid SRS answer")
			}
		})
	}
	for _, test := range []struct {
		name, before, offer string
		role                recording.Role
		valid               bool
	}{
		{"SRC pause", recOffer, paused, recording.SRC, true},
		{"SRC resume", paused, recOffer, recording.SRC, true},
		{"SRC removal", recOffer, removed, recording.SRC, true},
		{"SRS removal by retaining zero port", recOffer, removed, recording.SRS, true},
		{"SRS cannot restore a removed stream", removed, recOffer, recording.SRS, false},
		{"SRS cannot add recorded streams", recOffer, recOffer + "m=audio 40528 RTP/AVP 0\r\na=label:track-c\r\n", recording.SRS, false},
		{"SRS cannot drop a section instead of zeroing its port", recOffer, strings.Split(recOffer, "m=video")[0], recording.SRS, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := recDescription(t, test.before)
			after := recDescription(t, test.offer)
			if err := recording.ValidateOfferChange(test.role, before, after); (err == nil) != test.valid {
				t.Fatalf("eligibility for recording offer = %v, want valid=%t", err, test.valid)
			}
		})
	}
}

// recEntities independently interprets the wire MIME with the standard
// library and parses the complete SDP using the project's Pion baseline.
func recEntities(t *testing.T, message *sip.Message) (*sdp.SessionDescription, []byte) {
	t.Helper()
	if message.Body() == nil || len(message.Body().Bytes()) == 0 {
		return nil, nil
	}
	kind, params, err := mime.ParseMediaType(recField(message, "Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	payload := message.Body().Bytes()
	switch kind {
	case "application/sdp":
		return recDescription(t, string(payload)), nil
	case "application/rs-metadata+xml":
		if got := recField(message, "Content-Disposition"); !strings.HasPrefix(got, "recording-session") {
			t.Fatalf("metadata disposition = %q", got)
		}
		return nil, payload
	case "multipart/mixed":
		reader := multipart.NewReader(bytes.NewReader(payload), params["boundary"])
		var offer *sdp.SessionDescription
		var metadata []byte
		for {
			part, err := reader.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(part)
			if err != nil {
				t.Fatal(err)
			}
			switch part.Header.Get("Content-Type") {
			case "application/sdp":
				if offer != nil {
					t.Fatal("duplicate SDP part")
				}
				offer = recDescription(t, string(data))
			case "application/rs-metadata+xml":
				if metadata != nil || !strings.HasPrefix(part.Header.Get("Content-Disposition"), "recording-session") {
					t.Fatal("duplicate or misclassified recording metadata")
				}
				metadata = data
			default:
				t.Fatalf("unexpected SIPREC part type %q", part.Header.Get("Content-Type"))
			}
		}
		return offer, metadata
	default:
		t.Fatalf("unexpected SIPREC body type %q", kind)
		return nil, nil
	}
}

func recRequireDescription(t *testing.T, got *sdp.SessionDescription, text string) {
	t.Helper()
	if got == nil {
		t.Fatal("full SDP absent")
	}
	want := recDescription(t, text)
	gotWire, err := got.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	wantWire, err := want.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotWire, wantWire) {
		t.Fatalf("full SDP = %q, want %q", gotWire, wantWire)
	}
}

func TestRecordingBothRolesExchangeFullDescriptionsOverUDP(t *testing.T) {
	for _, test := range []struct {
		name     string
		role     recording.Role
		offer    string
		answer   string
		metadata string
	}{
		{name: "SRC initiates with labeled offer", role: recording.SRC, offer: recOffer, answer: recAnswer},
		{name: "SRS initiates offerless", role: recording.SRS, offer: recOffer, answer: recAnswer, metadata: recMetadata},
		{name: "SRC initiates persistent zero-media dialog", role: recording.SRC, offer: recSDPHead, answer: recSDPHead},
	} {
		t.Run(test.name, func(t *testing.T) {
			source, sourceNative := recEndpoint(t, sipforge.LoggingConfig{})
			destination, destinationNative := recEndpoint(t, sipforge.LoggingConfig{})
			clientTransport := recUDP(t, source)
			serverTransport := recUDP(t, destination)
			recExchange(t, t.Context(), t.Context(), source, sourceNative, destination, destinationNative,
				clientTransport, serverTransport.LocalAddr(), "sip", nil, test.role, test.offer, test.answer, test.metadata, test.offer == recSDPHead)
		})
	}
}

func recExchange(t *testing.T, clientCtx, serverCtx context.Context, source *sipforge.Endpoint, sourceNative *invite.Service,
	destination *sipforge.Endpoint, destinationNative *invite.Service, clientTransport *sipforge.Transport, serverAddr netip.AddrPort,
	scheme string, policy *sipforge.TLSClientPolicy, initiator recording.Role, offerText, answerText, metadataText string, proveIndependence bool,
) []string {
	t.Helper()
	callerRole, calleeRole := "+sip.src", "+sip.srs"
	if initiator == recording.SRS {
		callerRole, calleeRole = calleeRole, callerRole
	}
	clientService, err := recording.Register(sourceNative, recording.VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	serverService, err := recording.Register(destinationNative, recording.VerifyOptions{
		RequireLabels: true, RequireMetadata: metadataText != "",
	})
	if err != nil {
		t.Fatal(err)
	}

	const callerUser, calleeUser = "src-private", "dest-private"
	callerContact := fmt.Sprintf("%s:%s@%s", scheme, callerUser, clientTransport.LocalAddr())
	calleeContact := fmt.Sprintf("%s:%s@%s", scheme, calleeUser, serverAddr)
	type accepted struct {
		session *recording.Session
		err     error
	}
	serverSessions := make(chan accepted, 1)
	serverStates := make(chan invite.StateEvent, 8)
	clientStates := make(chan invite.StateEvent, 8)
	acks := make(chan struct{}, 4)
	invalidSRSAnswer := make(chan error, 1)
	requests, responses := make(chan []byte, 8), make(chan []byte, 8)

	_, err = destination.RegisterModule(sipforge.Module{
		Name: "recording-network-test-capture-requests", Priority: -100,
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			switch in.Message().Method().Kind() {
			case sip.MethodInvite, sip.MethodAck:
				requests <- bytes.Clone(in.FrameBytes())
			}
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = destination.RegisterModule(sipforge.Module{
		Name: "recording-network-test-admit",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodInvite {
				return false
			}
			snapshot, err := sip.Parse(bytes.Clone(in.FrameBytes()))
			if err == nil && strings.Contains(recField(snapshot, "To"), "sip:communication-only@") {
				return false
			}
			if err != nil || !recording.RecognizeInvitation(snapshot, initiator) {
				serverSessions <- accepted{err: fmt.Errorf("wire invitation role %v was not recognized: %w", initiator, err)}
				return true
			}
			if initiator == recording.SRC {
				verified, err := serverService.VerifySRC(in)
				if verified.Response != nil {
					defer verified.Response.Release()
				}
				if err != nil || !verified.Classified || verified.Offer == nil || verified.Response != nil {
					serverSessions <- accepted{err: fmt.Errorf("valid SRC invitation failed verification: %w", err)}
					return true
				}
			}
			session, err := serverService.NewServer(in, invite.ServerOptions{
				Dialog:         sipforge.ServerDialogOptions{ContactText: []byte("<" + calleeContact + ">")},
				SessionOptions: invite.SessionOptions{OnState: func(_ *invite.Session, event invite.StateEvent) { serverStates <- event }},
			})
			serverSessions <- accepted{session: session, err: err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = source.RegisterModule(sipforge.Module{
		Name: "recording-network-test-capture-responses", Priority: -100,
		ReceiveResponse: func(in *sipforge.ReceiveContext) bool {
			if in.Message().StatusCode() == 200 {
				responses <- bytes.Clone(in.FrameBytes())
			}
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	clientOptions := invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { clientStates <- event },
		OnACK:   func(*invite.Session) { acks <- struct{}{} },
	}
	if initiator == recording.SRS {
		sendOnly := recDescription(t, strings.Replace(answerText, "a=recvonly", "a=sendonly", 1))
		clientOptions.OnOffer = func(native *invite.Session, _ *sdp.SessionDescription) {
			invalidSRSAnswer <- native.SetAnswer(sendOnly)
		}
	}
	client, err := clientService.NewClient(initiator, sipforge.ClientDialogOptions{
		LocalText: []byte("<" + callerContact + ">"), RemoteText: []byte("<" + calleeContact + ">"),
		ContactText: []byte("<" + callerContact + ">"), TargetText: []byte(calleeContact),
	}, clientOptions)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Release()
	var initialDescription *sdp.SessionDescription
	var initialMetadata []byte
	if initiator == recording.SRC {
		initialDescription = recDescription(t, offerText)
		if metadataText != "" {
			initialMetadata = []byte(metadataText)
		}
	}
	out, err := client.PrepareInvite(initialDescription, initialMetadata)
	if err != nil {
		t.Fatal(err)
	}
	peer := serverAddr
	if scheme == "sips" {
		peer = netip.AddrPort{}
	}
	sent, pending, err := client.SendInvite(clientCtx, out, clientTransport, peer, invite.ClientSendOptions{TLSClientPolicy: policy})
	if err != nil {
		out.Release()
		t.Fatal(err)
	}
	if !pending && sent.Err != nil {
		t.Fatal(sent.Err)
	}
	invitation := recParse(t, recAwait(t, requests))
	if invitation.Method().Kind() != sip.MethodInvite || !strings.EqualFold(recField(invitation, "Require"), "siprec") {
		t.Fatalf("wire invitation method=%s Require=%q", invitation.Method().Token(), recField(invitation, "Require"))
	}
	if got := recField(invitation, "Contact"); !strings.HasSuffix(got, ">;"+callerRole) {
		t.Fatalf("request Contact does not bear the sender's role: %q", got)
	}
	if from, to := recField(invitation, "From"), recField(invitation, "To"); !strings.Contains(from, scheme+":"+callerUser+"@") || !strings.Contains(to, scheme+":"+calleeUser+"@") {
		t.Fatalf("recording invitation party identities = %q, %q", from, to)
	}
	initialWireOffer, initialWireMetadata := recEntities(t, invitation)
	if initiator == recording.SRC {
		recRequireDescription(t, initialWireOffer, offerText)
		if string(initialWireMetadata) != metadataText {
			t.Fatal("SRC invitation lost recording metadata")
		}
		if metadataText == recMetadata {
			recRequireLabels(t, initialWireOffer, initialWireMetadata)
		}
	} else if initialWireOffer != nil || len(initialWireMetadata) != 0 {
		t.Fatal("SRS invitation was not offerless")
	}

	selected := recAwait(t, serverSessions)
	if selected.err != nil || selected.session == nil {
		t.Fatalf("adopt incoming recording dialog: %v", selected.err)
	}
	server := selected.session
	defer server.Release()
	finalDescription := recDescription(t, answerText)
	var finalMetadata []byte
	if initiator == recording.SRS {
		finalDescription = recDescription(t, offerText)
		if metadataText != "" {
			finalMetadata = []byte(metadataText)
		}
	}
	out, err = server.PrepareResponse(200, "", finalDescription, finalMetadata)
	if err != nil {
		t.Fatal(err)
	}
	sent, pending, err = server.SendResponse(serverCtx, out)
	if err != nil {
		out.Release()
		t.Fatal(err)
	}
	if !pending && sent.Err != nil {
		t.Fatal(sent.Err)
	}
	final := recParse(t, recAwait(t, responses))
	if got := recField(final, "Contact"); !strings.HasSuffix(got, ">;"+calleeRole) {
		t.Fatalf("response Contact does not bear the sender's role: %q", got)
	}
	finalWireDescription, finalWireMetadata := recEntities(t, final)
	if initiator == recording.SRC {
		recRequireDescription(t, finalWireDescription, answerText)
		if len(finalWireMetadata) != 0 {
			t.Fatal("SRS answer unexpectedly gained metadata")
		}
	} else {
		recRequireDescription(t, finalWireDescription, offerText)
		found, present, err := recording.FindMetadata(final, false)
		if err != nil || present != (metadataText != "") || string(found) != metadataText || string(finalWireMetadata) != metadataText {
			t.Fatalf("SRC final response lost independently discoverable metadata: present=%t error=%v", present, err)
		}
		if metadataText == recMetadata {
			recRequireLabels(t, finalWireDescription, found)
		}
	}

	for recAwait(t, clientStates).State != invite.Connecting {
	}
	if initiator == recording.SRS {
		if err := recAwait(t, invalidSRSAnswer); !errors.Is(err, invite.ErrInvalidDescription) {
			t.Fatalf("native SRS SetAnswer accepted incompatible sendonly answer: %v", err)
		}
		if draft, err := client.PrepareACK(); draft != nil || !errors.Is(err, sipforge.ErrDialogState) {
			if draft != nil {
				draft.Release()
			}
			t.Fatalf("SRS could prepare ACK before a valid answer: %v", err)
		}
		if err := client.SetAnswer(recDescription(t, answerText)); err != nil {
			t.Fatal(err)
		}
	}
	recAwait(t, acks)
	ack, err := client.PrepareACK()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SendACK(clientCtx, ack); err != nil {
		ack.Release()
		t.Fatal(err)
	}
	ackMessage := recParse(t, recAwait(t, requests))
	if ackMessage.Method().Kind() != sip.MethodAck || recField(ackMessage, "Call-ID") != recField(invitation, "Call-ID") || recField(ackMessage, "To") != recField(final, "To") {
		t.Fatalf("on-wire ACK does not identify the accepted recording dialog: Call-ID=%q, To=%q", recField(ackMessage, "Call-ID"), recField(ackMessage, "To"))
	}
	ackAnswer, ackMetadata := recEntities(t, ackMessage)
	if initiator == recording.SRS {
		recRequireDescription(t, ackAnswer, answerText)
	} else if ackAnswer != nil {
		t.Fatal("SRC-initiated success ACK incorrectly carried another SDP")
	}
	if len(ackMetadata) != 0 {
		t.Fatal("ACK unexpectedly gained recording metadata")
	}
	for recAwait(t, serverStates).State != invite.Confirmed {
	}
	for recAwait(t, clientStates).State != invite.Confirmed {
	}
	if client.Info().Dialog.CallID == "" || client.Info().Dialog.CallID != server.Info().Dialog.CallID {
		t.Fatalf("confirmed peers did not share recording Call-ID: client=%+v server=%+v", client.Info(), server.Info())
	}
	key := client.Info().Dialog
	if proveIndependence {
		ended := recEndCommunicationCall(t, source, sourceNative, destination, destinationNative)
		if ended == key.CallID || client.Info().State != invite.Confirmed || server.Info().State != invite.Confirmed ||
			!client.Info().Participating || !server.Info().Participating {
			t.Fatalf("ending communication call %q changed recording dialog: client=%+v server=%+v", ended, client.Info(), server.Info())
		}
	}
	return []string{key.CallID, key.LocalTag, key.RemoteTag, "z9hG4bK", callerUser, calleeUser, "media-origin-canary", "<recording", "track-a", "track-b", "recording-server-identity-canary", "recording-client-identity-canary"}
}

func recEndCommunicationCall(t *testing.T, source *sipforge.Endpoint, sourceNative *invite.Service,
	destination *sipforge.Endpoint, destinationNative *invite.Service,
) string {
	t.Helper()
	// Give the communication session its own UDP write directions on the
	// same endpoints as the recording session.
	transport := recUDP(t, source)
	peer := recUDP(t, destination).LocalAddr()
	remote := "sip:communication-only@" + peer.String()
	local := "sip:ordinary@" + transport.LocalAddr().String()
	clientDialog, err := source.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte("<" + local + ">"), RemoteText: []byte("<" + remote + ">"),
		ContactText: []byte("<" + local + ">"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer clientDialog.Release()
	clientStates, serverStates := make(chan invite.StateEvent, 8), make(chan invite.StateEvent, 8)
	client, err := sourceNative.NewClient(clientDialog, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { clientStates <- event },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Release()
	byes := make(chan []byte, 2)
	_, err = source.RegisterModule(sipforge.Module{Name: "test-separate-communication-bye", Priority: -100,
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() == sip.MethodBye && in.Transport().LocalAddr() == transport.LocalAddr() {
				byes <- bytes.Clone(in.FrameBytes())
			}
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	type adoption struct {
		session *invite.Session
		err     error
	}
	adopted := make(chan adoption, 1)
	_, err = destination.RegisterModule(sipforge.Module{Name: "test-separate-communication-session", Priority: 10,
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodInvite {
				return false
			}
			session, err := destinationNative.NewServer(in, invite.ServerOptions{
				Dialog: sipforge.ServerDialogOptions{ContactText: []byte("<" + remote + ">")},
				SessionOptions: invite.SessionOptions{
					OnState: func(_ *invite.Session, event invite.StateEvent) { serverStates <- event },
				},
			})
			adopted <- adoption{session, err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := client.PrepareInvite(recDescription(t, recOffer))
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := client.SendInvite(t.Context(), out, transport, peer, invite.ClientSendOptions{})
	if err != nil {
		out.Release()
	}
	if err != nil || !pending && result.Err != nil {
		t.Fatalf("send communication INVITE: %+v, %v", result, err)
	}
	incoming := recAwait(t, adopted)
	if incoming.err != nil || incoming.session == nil {
		t.Fatalf("adopt communication session: %v", incoming.err)
	}
	defer incoming.session.Release()
	out, err = incoming.session.PrepareResponse(200, "", recDescription(t, recAnswer))
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err = incoming.session.SendResponse(t.Context(), out)
	if err != nil {
		out.Release()
	}
	if err != nil || !pending && result.Err != nil {
		t.Fatalf("accept communication INVITE: %+v, %v", result, err)
	}
	for recAwait(t, serverStates).State != invite.Confirmed {
	}
	for recAwait(t, clientStates).State != invite.Confirmed {
	}
	callID := client.Info().Dialog.CallID
	// The UAS can send BYE after its 2xx write has completed and the peer's
	// ACK has arrived. Its direction is independent of the client's ACK.
	ending, err := incoming.session.PrepareEnd(invite.Cause{})
	if err != nil {
		t.Fatal(err)
	}
	defer ending.Release()
	if err := ending.Send(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := recField(recParse(t, recAwait(t, byes)), "Call-ID"); got != callID {
		t.Fatalf("communication UDP flow received BYE for Call-ID %q, want %q", got, callID)
	}
	for recAwait(t, serverStates).State != invite.Disconnected {
	}
	for recAwait(t, clientStates).State != invite.Disconnected {
	}
	return callID
}

func recRawPeer(t *testing.T) *net.UDPConn {
	t.Helper()
	peer, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(recLoopback))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer
}

func recPeerMessage(t *testing.T, peer *net.UDPConn, onlyTryingMayArrive bool) *sip.Message {
	t.Helper()
	deadline := time.Now().Add(recWait)
	if onlyTryingMayArrive {
		deadline = time.Now().Add(25 * time.Millisecond)
	}
	if err := peer.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, 8192)
	for {
		n, _, err := peer.ReadFromUDPAddrPort(wire)
		if onlyTryingMayArrive && errors.Is(err, os.ErrDeadlineExceeded) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		message := recParse(t, wire[:n])
		if message.StatusCode() == 100 {
			continue
		}
		if onlyTryingMayArrive {
			t.Fatalf("vetoed recording draft reached UDP peer: request=%t status=%d", message.IsRequest(), message.StatusCode())
		}
		return message
	}
}

func recRemoveContactFeature(message *sip.Message) error {
	index, contact, found := message.FindHeaderByType(sip.HeaderContact, 0)
	value, _, marked := strings.Cut(string(contact.Value()), ";+sip.")
	if !found || !marked {
		return errors.New("fixture Contact never carried its SIPREC feature")
	}
	row, n, err := sip.ParseHeaderValue([]byte("Contact"), []byte(value))
	if err != nil || n != len(value) {
		return fmt.Errorf("parse edited fixture Contact at %d: %w", n, err)
	}
	return message.ReplaceHeader(index, row)
}

const recInitialMetadataCanary = "<original-recording-snapshot/>"
const recEditedMetadataCanary = "<replacement-recording-snapshot/>"

func TestRecordingInviteCannotTransmitWithEditedRoleRequireOrMetadata(t *testing.T) {
	for _, test := range []struct {
		name       string
		beforeSend bool
		edit       func(*sip.Message, *sdp.SessionDescription) error
	}{
		{name: "draft strips Contact role", beforeSend: true,
			edit: func(message *sip.Message, _ *sdp.SessionDescription) error { return recRemoveContactFeature(message) }},
		{name: "hook strips Contact role",
			edit: func(message *sip.Message, _ *sdp.SessionDescription) error { return recRemoveContactFeature(message) }},
		{name: "hook strips Require", edit: func(message *sip.Message, _ *sdp.SessionDescription) error {
			_, removed, err := message.RemoveHeaderByType(sip.HeaderRequire, 0)
			if err == nil && !removed {
				return errors.New("fixture did not have a Require row")
			}
			return err
		}},
		{name: "hook changes metadata", edit: func(message *sip.Message, offer *sdp.SessionDescription) error {
			return recording.SetBody(message, offer, []byte(recEditedMetadataCanary))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
			transport, peer := recUDP(t, endpoint), recRawPeer(t)
			peerAddress := peer.LocalAddr().(*net.UDPAddr).AddrPort()
			local, remote := "sip:src@"+transport.LocalAddr().String(), "sip:srs@"+peerAddress.String()
			service, err := recording.Register(native, recording.VerifyOptions{})
			if err != nil {
				t.Fatal(err)
			}
			session, err := service.NewClient(recording.SRC, sipforge.ClientDialogOptions{
				LocalText: []byte("<" + local + ">"), RemoteText: []byte("<" + remote + ">"),
			}, invite.SessionOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Release()
			offer := recDescription(t, recSDPHead)
			var editEnabled atomic.Bool
			editEnabled.Store(true)
			edited := make(chan error, 1)
			if !test.beforeSend {
				_, err := endpoint.RegisterModule(sipforge.Module{Name: "test-edit-recording-invite",
					TransmitRequest: func(out *sipforge.SendContext) error {
						if !editEnabled.Load() {
							return nil
						}
						err := test.edit(out.Message(), offer)
						select {
						case edited <- err:
						default:
						}
						return err
					},
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			out, err := session.PrepareInvite(offer, []byte(recInitialMetadataCanary))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if out.Message() != nil {
					out.Release()
				}
			}()
			if test.beforeSend {
				if err := test.edit(out.Message(), offer); err != nil {
					t.Fatal(err)
				}
			}
			result, pending, err := session.SendInvite(t.Context(), out, transport, peerAddress, invite.ClientSendOptions{})
			if !test.beforeSend {
				if editErr := recAwait(t, edited); editErr != nil {
					t.Fatalf("fixture transmit edit itself rejected the INVITE: %v", editErr)
				}
			}
			if err == nil && result.Err == nil || pending || result.Count != 0 || out.Message() == nil || session.Info().State != invite.Null {
				t.Fatalf("edited INVITE admission = %+v, pending=%t error=%v state=%v owned=%t", result, pending, err, session.Info().State, out.Message() != nil)
			}
			recPeerMessage(t, peer, true)

			editEnabled.Store(false)
			unchanged, err := session.PrepareInvite(offer, []byte(recInitialMetadataCanary))
			if err != nil {
				t.Fatal(err)
			}
			result, pending, err = session.SendInvite(t.Context(), unchanged, transport, peerAddress, invite.ClientSendOptions{})
			if err != nil {
				unchanged.Release()
			}
			if err != nil || pending || result.Err != nil {
				t.Fatalf("valid INVITE after veto = %+v, pending=%t error=%v", result, pending, err)
			}
			actual := recPeerMessage(t, peer, false)
			if !recording.RecognizeInvitation(actual, recording.SRC) || !strings.EqualFold(recField(actual, "Require"), "siprec") ||
				!strings.HasSuffix(recField(actual, "Contact"), ">;+sip.src") {
				t.Fatalf("eventual INVITE markers Require=%q Contact=%q", recField(actual, "Require"), recField(actual, "Contact"))
			}
			description, metadata := recEntities(t, actual)
			recRequireDescription(t, description, recSDPHead)
			if string(metadata) != recInitialMetadataCanary {
				t.Fatal("wire INVITE carried altered recording metadata")
			}
		})
	}
}

func TestRecordingSuccessResponseCannotTransmitWithEditedRoleOrMetadata(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*sip.Message, *sdp.SessionDescription) error
	}{
		{name: "hook strips Contact role", edit: func(message *sip.Message, _ *sdp.SessionDescription) error {
			return recRemoveContactFeature(message)
		}},
		{name: "hook changes metadata", edit: func(message *sip.Message, offer *sdp.SessionDescription) error {
			return recording.SetBody(message, offer, []byte(recEditedMetadataCanary))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, native := recEndpoint(t, sipforge.LoggingConfig{})
			transport, peer := recUDP(t, endpoint), recRawPeer(t)
			service, err := recording.Register(native, recording.VerifyOptions{})
			if err != nil {
				t.Fatal(err)
			}
			type admitted struct {
				session *recording.Session
				err     error
			}
			incoming := make(chan admitted, 1)
			_, err = endpoint.RegisterModule(sipforge.Module{Name: "test-recording-response-admission",
				ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
					if !recording.RecognizeInvitation(in.Message(), recording.SRS) {
						return false
					}
					session, err := service.NewServer(in, invite.ServerOptions{
						Dialog: sipforge.ServerDialogOptions{ContactText: []byte("<sip:src@" + transport.LocalAddr().String() + ">")},
					})
					incoming <- admitted{session, err}
					return true
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			offer := recDescription(t, recOffer)
			var editEnabled atomic.Bool
			editEnabled.Store(true)
			edited := make(chan error, 1)
			_, err = endpoint.RegisterModule(sipforge.Module{Name: "test-edit-recording-success",
				TransmitResponse: func(out *sipforge.SendContext) error {
					if out.Message().StatusCode() != 200 || !editEnabled.Load() {
						return nil
					}
					err := test.edit(out.Message(), offer)
					edited <- err
					return err
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			wire := recInviteWire(transport.LocalAddr().String(), peer.LocalAddr().String(), ">;+sip.srs", "Require: siprec\r\n", nil)
			if _, err := peer.WriteToUDPAddrPort(wire, transport.LocalAddr()); err != nil {
				t.Fatal(err)
			}
			got := recAwait(t, incoming)
			if got.err != nil || got.session == nil {
				t.Fatalf("admit offerless SRS: %v", got.err)
			}
			defer got.session.Release()
			out, err := got.session.PrepareResponse(200, "", offer, []byte(recInitialMetadataCanary))
			if err != nil {
				t.Fatal(err)
			}
			result, pending, err := got.session.SendResponse(t.Context(), out)
			if out.Message() != nil {
				out.Release()
			}
			if editErr := recAwait(t, edited); editErr != nil {
				t.Fatalf("fixture transmit edit itself rejected the 2xx: %v", editErr)
			}
			if err == nil && result.Err == nil || pending || result.Count != 0 || got.session.Info().State == invite.Connecting {
				t.Fatalf("edited 2xx admission = %+v, pending=%t error=%v state=%v", result, pending, err, got.session.Info().State)
			}
			recPeerMessage(t, peer, true)

			editEnabled.Store(false)
			unchanged, err := got.session.PrepareResponse(200, "", offer, []byte(recInitialMetadataCanary))
			if err != nil {
				t.Fatal(err)
			}
			result, pending, err = got.session.SendResponse(t.Context(), unchanged)
			if err != nil {
				unchanged.Release()
			}
			if err != nil || pending || result.Err != nil {
				t.Fatalf("valid 2xx after veto = %+v, pending=%t error=%v", result, pending, err)
			}
			actual := recPeerMessage(t, peer, false)
			if actual.StatusCode() != 200 || !strings.HasSuffix(recField(actual, "Contact"), ">;+sip.src") {
				t.Fatalf("eventual 2xx status = %d, Contact = %q", actual.StatusCode(), recField(actual, "Contact"))
			}
			description, metadata := recEntities(t, actual)
			recRequireDescription(t, description, recOffer)
			if string(metadata) != recInitialMetadataCanary {
				t.Fatal("wire 2xx carried altered recording metadata")
			}
		})
	}
}
