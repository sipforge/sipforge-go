package invite

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

// RecordingMetadataPolicy selects the auxiliary metadata entities understood
// in an initial INVITE that requires SIPREC.
type RecordingMetadataPolicy uint8

const (
	// RecordingMetadataDisabled uses ordinary INVITE content checks.
	RecordingMetadataDisabled RecordingMetadataPolicy = iota
	// RecordingMetadataCurrent recognizes application/rs-metadata+xml.
	RecordingMetadataCurrent
	// RecordingMetadataLegacy also recognizes application/rs-metadata.
	RecordingMetadataLegacy
)

const recordingOption = "siprec"

func (policy RecordingMetadataPolicy) forInvitation(message sipforge.MessageView) (RecordingMetadataPolicy, error) {
	if policy > RecordingMetadataLegacy {
		return RecordingMetadataDisabled, fmt.Errorf("%w: invalid recording metadata policy", sipforge.ErrInvalidTransaction)
	}
	if policy == RecordingMetadataDisabled || !initialInvitation(message) {
		return RecordingMetadataDisabled, nil
	}
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if row.Type() != sip.HeaderRequire {
			continue
		}
		for tag := range bytes.SplitSeq(row.Value(), []byte(",")) {
			if text.CompareFold(bytes.Trim(tag, " \t"), []byte(recordingOption)) == 0 {
				return policy, nil
			}
		}
	}
	return RecordingMetadataDisabled, nil
}

// VerifyOptions supplies local capabilities for an initial invitation.
// SupportedOptions and Languages are case-insensitive. An empty Languages
// slice accepts any content language. AcceptOffer is called synchronously
// with its own SDP copy and may return an error to decline the offer.
type VerifyOptions struct {
	SupportedOptions []string
	Languages        []string
	AcceptOffer      func(*sdp.SessionDescription) error
	PrepareRejection bool
	// Reliability selects the local 100rel policy for this invitation.
	Reliability ReliabilityPolicy
	// SessionTimer selects the local timer policy for this invitation.
	SessionTimer SessionTimerOptions
	// TrickleICE selects the local Trickle ICE policy for this invitation.
	TrickleICE TrickleICEPolicy
	// RecordingMetadata opts into SIPREC auxiliary MIME entities with a
	// recording-session disposition and recognizes the siprec required option.
	// The caller verifies recording roles and interprets metadata independently
	// of SDP verification.
	RecordingMetadata RecordingMetadataPolicy
}

// Verification contains the independent offer on success and the owned,
// unsent response when verification prepares a rejection.
type Verification struct {
	Offer    *sdp.SessionDescription
	Response *sipforge.SendContext
}

// VerifyInvite checks an incoming initial INVITE without accepting it.
// Keep in and the option slices stable through the call. A rejected request
// returns an error. When requested and preparation succeeds, it also returns
// an owned response for the caller to send or release.
func (s *Service) VerifyInvite(in *sipforge.ReceiveContext, options VerifyOptions) (Verification, error) {
	if s == nil || in == nil || !initialInvitation(in.Message()) {
		return Verification{}, sipforge.ErrInvalidTransaction
	}
	if err := s.validateReliability(options.Reliability); err != nil {
		return Verification{}, err
	}
	if options.TrickleICE > TrickleICERequired {
		return Verification{}, ErrInvalidTrickleICE
	}
	timer, err := s.validateSessionTimer(options.SessionTimer)
	if err != nil {
		return Verification{}, err
	}
	message := in.Message()
	recording, err := options.RecordingMetadata.forInvitation(message)
	if err != nil {
		return Verification{}, err
	}
	supported := make([]string, 0, len(options.SupportedOptions)+4)
	for _, option := range options.SupportedOptions {
		if !strings.EqualFold(option, reliabilityOption) && !strings.EqualFold(option, timerOption) &&
			!strings.EqualFold(option, trickleOption) {
			supported = append(supported, option)
		}
	}
	if options.Reliability != ReliabilityDisabled {
		supported = append(supported, reliabilityOption)
	}
	if timer.Policy != SessionTimerDisabled {
		supported = append(supported, timerOption)
	}
	if options.TrickleICE != TrickleICEDisabled {
		supported = append(supported, trickleOption)
	}
	if recording != RecordingMetadataDisabled {
		supported = append(supported, recordingOption)
	}
	if fields := unsupportedInviteOptions(message, supported); len(fields) != 0 {
		return s.rejectInvite(in, options, 420, fmt.Errorf("unsupported required SIP option"),
			fields...)
	}
	if _, code := serverReliability(options.Reliability, message); code == 421 {
		return s.rejectInvite(in, options, 421, fmt.Errorf("required reliable SIP progress is unavailable"),
			verificationField{name: "Require", value: reliabilityOption})
	}
	if verifyServerTimerPolicy(timer.Policy, message) == 421 {
		return s.rejectInvite(in, options, 421, serverTimerRejectionError(421),
			verificationField{name: "Require", value: timerOption})
	}
	if _, err := requestTimerFieldsForServer(timer.Policy, message); err != nil {
		return s.rejectInvite(in, options, 400, err)
	}
	if _, err := parseTrickleWire(message); err != nil {
		return s.rejectInvite(in, options, 400, err)
	}
	for _, language := range options.Languages {
		if _, err := sip.BorrowMethod([]byte(language)); err != nil {
			return Verification{}, fmt.Errorf("invalid configured content language: %w", err)
		}
	}
	offer, unsupported, err := selectInvitationDescription(message, options.Languages, recording)
	if err != nil {
		return s.rejectInvite(in, options, 400, err)
	}
	if unsupported != 0 {
		return s.rejectInvite(in, options, 415, fmt.Errorf("unsupported required SIP content"),
			unsupported.acceptFields(options.Languages, recording)...)
	}
	if offer != nil && options.AcceptOffer != nil {
		copy, err := cloneDescription(offer)
		if err != nil {
			return Verification{}, err
		}
		if err := options.AcceptOffer(copy); err != nil {
			return s.rejectInvite(in, options, 488, err,
				verificationField{name: "Warning", value: `305 sipforge "Incompatible media format"`})
		}
	}
	return Verification{Offer: offer}, nil
}

func inspectInvitation(message sipforge.MessageView, languages []string) (*sdp.SessionDescription, error) {
	return inspectProfileInvitation(message, languages, RecordingMetadataDisabled)
}

func inspectProfileInvitation(message sipforge.MessageView, languages []string, recording RecordingMetadataPolicy) (*sdp.SessionDescription, error) {
	offer, unsupported, err := selectInvitationDescription(message, languages, recording)
	if err != nil {
		return nil, err
	}
	if unsupported != 0 {
		return nil, fmt.Errorf("%w: unsupported required SIP content", ErrInvalidDescription)
	}
	return offer, nil
}

func selectInvitationDescription(message sipforge.MessageView, languages []string, recording RecordingMetadataPolicy) (*sdp.SessionDescription, unsupportedContent, error) {
	scan, offer, err := selectInvitationContent(message, languages, recording)
	return offer, scan.unsupported, err
}

func selectInvitationContent(message sipforge.MessageView, languages []string, recording RecordingMetadataPolicy) (invitationContents, *sdp.SessionDescription, error) {
	withBody, ok := message.(interface{ Body() *sip.Body })
	if !ok {
		return invitationContents{}, nil, sipforge.ErrInvalidTransaction
	}
	body := withBody.Body()
	media, err := descriptionEntityMedia(message, body.MediaType(), true)
	scan := invitationContents{recording: recording}
	if err == nil {
		err = scan.inspect(body, media, message, languages, 0)
	}
	if err != nil || scan.unsupported != 0 || !scan.description.found {
		return scan, nil, err
	}
	offer, err := parseFullDescription(scan.description.payload)
	return scan, offer, err
}

func initialInvitation(message sipforge.MessageView) bool {
	if message == nil || !message.IsRequest() || message.Method().Kind() != sip.MethodInvite {
		return false
	}
	found := false
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if row.Type() != sip.HeaderTo {
			continue
		}
		address, ok := row.Address()
		if _, tagged := address.Tag(); found || !ok || tagged {
			return false
		}
		found = true
	}
	return found
}

func unsupportedInviteOptions(message sipforge.MessageView, supported []string) []verificationField {
	known := make(map[string]bool, len(supported))
	for _, option := range supported {
		known[strings.ToLower(option)] = true
	}
	var unsupported []string
	for i := range message.HeaderCount() {
		header, _ := message.HeaderAt(i)
		if header.Type() != sip.HeaderRequire {
			continue
		}
		// The typed accessor caps structural list entries per row.
		// Require is a list of tokens with no quoted commas.
		for tag := range strings.SplitSeq(string(header.Value()), ",") {
			tag = strings.TrimSpace(tag)
			if _, err := sip.BorrowMethod([]byte(tag)); err != nil {
				continue
			}
			key := strings.ToLower(tag)
			if !known[key] {
				known[key] = true
				unsupported = append(unsupported, tag)
			}
		}
	}
	var fields []verificationField
	for group := range slices.Chunk(unsupported, 32) {
		fields = append(fields, verificationField{name: "Unsupported", value: strings.Join(group, ", ")})
	}
	return fields
}

type unsupportedContent uint8

const (
	unsupportedType unsupportedContent = 1 << iota
	unsupportedEncoding
	unsupportedLanguage
)

type invitationContents struct {
	description      descriptionCandidate
	unsupported      unsupportedContent
	recording        RecordingMetadataPolicy
	recordingXML     []byte
	recordingPresent bool
}

func (scan *invitationContents) inspect(body *sip.Body, media sip.MediaType, headers descriptionHeaders, languages []string, depth int) error {
	described := len(media.Type) != 0
	if !described && len(body.Bytes()) == 0 {
		return nil
	}
	mixed := descriptionMediaIs(media, "multipart", "mixed")
	sdp := descriptionMediaIs(media, "application", "sdp")
	disposition, optional, err := inviteContentDisposition(headers)
	if err != nil {
		return err
	}
	recording := disposition == "recording-session" && scan.recording.recognizes(media) && hasRecordingDisposition(headers)
	incompatible := invitationContentSupport(headers, languages, depth == 0)
	if !sdp && !mixed && !recording || sdp && disposition != "" && disposition != "session" ||
		mixed && disposition != "" && disposition != "render" && disposition != "session" {
		incompatible |= unsupportedType
	}
	if incompatible != 0 {
		if !optional {
			scan.unsupported |= incompatible
		}
		return nil
	}
	if sdp {
		return scan.description.scan(body, media, headers, depth)
	}
	if recording {
		if scan.recordingPresent {
			return fmt.Errorf("%w: multiple recording metadata entities", ErrInvalidDescription)
		}
		scan.recordingXML, scan.recordingPresent = body.Bytes(), true
		return nil
	}
	if depth >= descriptionMultipartDepth {
		return fmt.Errorf("%w: multipart/mixed nesting exceeds the limit", ErrInvalidDescription)
	}
	parts, err := body.Multipart()
	if err == nil && parts == nil {
		parts, err = sip.ParseMultipart(body.Bytes(), media)
	}
	if err != nil {
		return fmt.Errorf("%w: inspect multipart/mixed: %w", ErrInvalidDescription, err)
	}
	for i := range parts.PartCount() {
		part := parts.PartAt(i)
		if err := scan.inspect(part.Body(), part.MediaType(), part, languages, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (policy RecordingMetadataPolicy) recognizes(media sip.MediaType) bool {
	if policy == RecordingMetadataDisabled || text.CompareFold(media.Type, []byte("application")) != 0 {
		return false
	}
	return text.CompareFold(media.Subtype, []byte("rs-metadata+xml")) == 0 ||
		policy == RecordingMetadataLegacy && text.CompareFold(media.Subtype, []byte("rs-metadata")) == 0
}

func hasRecordingDisposition(headers descriptionHeaders) bool {
	for i := range headers.HeaderCount() {
		row, _ := headers.HeaderAt(i)
		if text.CompareFold(row.WireName(), []byte("Content-Disposition")) == 0 {
			token, _, _ := bytes.Cut(row.Value(), []byte(";"))
			return text.CompareFold(bytes.Trim(token, " \t"), []byte("recording-session")) == 0
		}
	}
	return false
}

func invitationContentSupport(headers descriptionHeaders, languages []string, sipMessage bool) unsupportedContent {
	var unsupported unsupportedContent
	for i := range headers.HeaderCount() {
		header, _ := headers.HeaderAt(i)
		value := string(header.Value())
		name := strings.ToLower(string(header.WireName()))
		if name == "e" && sipMessage {
			name = "content-encoding"
		}
		switch name {
		case "content-encoding":
			for value := range strings.SplitSeq(value, ",") {
				if !strings.EqualFold(strings.TrimSpace(value), "identity") {
					unsupported |= unsupportedEncoding
				}
			}
		case "content-language":
			if len(languages) == 0 {
				continue
			}
			for value := range strings.SplitSeq(value, ",") {
				if !acceptsInviteLanguage(strings.TrimSpace(value), languages) {
					unsupported |= unsupportedLanguage
				}
			}
		}
	}
	return unsupported
}

func acceptsInviteLanguage(language string, supported []string) bool {
	language = strings.ToLower(language)
	for _, item := range supported {
		prefix := strings.ToLower(item)
		if prefix == "*" || language == prefix || strings.HasPrefix(language, prefix+"-") {
			return true
		}
	}
	return false
}

func inviteContentDisposition(headers descriptionHeaders) (string, bool, error) {
	found, optional := false, false
	var disposition string
	for i := range headers.HeaderCount() {
		row, _ := headers.HeaderAt(i)
		if !strings.EqualFold(string(row.WireName()), "Content-Disposition") {
			continue
		}
		if found {
			return "", false, fmt.Errorf("%w: repeated Content-Disposition", ErrInvalidDescription)
		}
		found = true
		token, parameters, _ := strings.Cut(string(row.Value()), ";")
		disposition = strings.ToLower(strings.TrimSpace(token))
		if _, err := sip.BorrowMethod([]byte(disposition)); err != nil {
			return "", false, fmt.Errorf("%w: invalid Content-Disposition", ErrInvalidDescription)
		}
		for parameters != "" {
			var parameter string
			parameter, parameters = takeDispositionParameter(parameters)
			name, value, _ := strings.Cut(parameter, "=")
			if strings.EqualFold(strings.TrimSpace(name), "handling") {
				optional = strings.EqualFold(strings.Trim(strings.TrimSpace(value), "\""), "optional")
			}
		}
	}
	return disposition, optional, nil
}

func takeDispositionParameter(parameters string) (string, string) {
	quoted, escaped := false, false
	for i, char := range parameters {
		switch {
		case escaped:
			escaped = false
		case quoted && char == '\\':
			escaped = true
		case char == '"':
			quoted = !quoted
		case !quoted && char == ';':
			return parameters[:i], parameters[i+1:]
		}
	}
	return parameters, ""
}

type verificationField struct{ name, value string }

func (unsupported unsupportedContent) acceptFields(languages []string, recording RecordingMetadataPolicy) []verificationField {
	var fields []verificationField
	if unsupported&unsupportedType != 0 {
		value := "application/sdp, multipart/mixed"
		if recording != RecordingMetadataDisabled {
			value += ", application/rs-metadata+xml"
		}
		if recording == RecordingMetadataLegacy {
			value += ", application/rs-metadata"
		}
		fields = append(fields, verificationField{name: "Accept", value: value})
	}
	if unsupported&unsupportedEncoding != 0 {
		fields = append(fields, verificationField{name: "Accept-Encoding", value: "identity"})
	}
	if unsupported&unsupportedLanguage != 0 {
		fields = append(fields, verificationField{name: "Accept-Language", value: strings.Join(languages, ", ")})
	}
	return fields
}

func (s *Service) rejectInvite(in *sipforge.ReceiveContext, options VerifyOptions, code int, cause error, fields ...verificationField) (Verification, error) {
	rejection := fmt.Errorf("verify initial INVITE (%d): %w", code, cause)
	if !options.PrepareRejection {
		return Verification{}, rejection
	}
	out, err := s.endpoint.NewResponse(in, code, "")
	if err != nil {
		return Verification{}, fmt.Errorf("%w: prepare rejection: %w", rejection, err)
	}
	for _, field := range fields {
		row, _, err := sip.ParseHeaderValue([]byte(field.name), []byte(field.value))
		if err == nil {
			err = out.Message().AppendHeader(row)
		}
		if err != nil {
			out.Release()
			return Verification{}, fmt.Errorf("%w: prepare rejection: %w", rejection, err)
		}
	}
	return Verification{Response: out}, rejection
}
