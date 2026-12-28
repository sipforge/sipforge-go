package invite

import (
	"bytes"
	"fmt"
	"net/netip"
	"strings"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	infoPackageField      = "Info-Package"
	infoDispositionField  = "Content-Disposition"
	trickleInfoSDPSubtype = "trickle-ice-sdpfrag"
)

func isInfoMethod(method sip.Method) bool { return bytes.Equal(method.Token(), []byte("INFO")) }

func infoPackageName(message sipforge.MessageView) (string, bool) {
	if message == nil {
		return "", true
	}
	var name string
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.WireName(), []byte(infoPackageField)) {
			continue
		}
		if name != "" {
			return "", false
		}
		value, _, _ := bytes.Cut(row.Value(), []byte(";"))
		token, err := sip.BorrowMethod(bytes.Trim(value, " \t"))
		if err != nil {
			return "", false
		}
		name = string(token.Token())
	}
	return name, true
}

func hasTrickleInfoPackage(message sipforge.MessageView) bool {
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.WireName(), []byte(infoPackageField)) {
			continue
		}
		name := bytes.Trim(row.Value(), " \t")
		if end := bytes.IndexAny(name, ";, \t"); end >= 0 {
			name = name[:end]
		}
		if bytes.Equal(name, []byte(trickleOption)) {
			return true
		}
	}
	return false
}

func prepareTrickleInfoBody(out *sipforge.SendContext, body []byte) error {
	message := out.Message()
	if message == nil || !message.IsRequest() || !isInfoMethod(message.Method()) {
		return sipforge.ErrInvalidTransaction
	}
	entity, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte(trickleInfoSDPSubtype)}, body)
	if err != nil {
		return err
	}
	if err := writeRecvInfo(message, InfoPackageSet{}); err != nil {
		return err
	}
	for _, field := range []string{infoPackageField, infoDispositionField, "Content-Type", "c", "Content-Encoding", "e"} {
		if err := removeReliabilityField(message, []byte(field)); err != nil {
			return err
		}
	}
	if err := appendInfoField(message, infoPackageField, trickleOption); err != nil {
		return err
	}
	if err := appendInfoField(message, infoDispositionField, infoPackageField); err != nil {
		return err
	}
	return message.SetBody(entity)
}

// inspectTrickleInfoRequest validates the package envelope and returns an
// independent body for fragment validation. Zero is a valid envelope.
func inspectTrickleInfoRequest(message sipforge.MessageView) ([]byte, int) {
	if message == nil || !message.IsRequest() || !isInfoMethod(message.Method()) {
		return nil, 400
	}
	packages := 0
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		switch {
		case bytes.EqualFold(row.WireName(), []byte(infoPackageField)):
			packages++
			if !bytes.Equal(bytes.Trim(row.Value(), " \t"), []byte(trickleOption)) {
				return nil, 400
			}
		case bytes.EqualFold(row.WireName(), []byte(recvInfoField)):
			return nil, 400
		}
	}
	if packages != 1 {
		return nil, 400
	}
	withBody, ok := message.(interface{ Body() *sip.Body })
	if !ok {
		return nil, 415
	}
	var selected trickleInfoEntity
	if code := selected.inspect(message, withBody.Body(), false, 0); code != 0 {
		return nil, code
	}
	if !selected.found {
		return nil, 415
	}
	return selected.body, 0
}

type trickleInfoEntity struct {
	found bool
	body  []byte
}

func (s *trickleInfoEntity) inspect(headers descriptionHeaders, body *sip.Body, scoped bool, depth int) int {
	disposition, _, err := inviteContentDisposition(headers)
	if err != nil {
		return 400
	}
	scoped = scoped || disposition == "info-package"
	media, err := descriptionEntityMedia(headers, body.MediaType(), depth == 0)
	if err != nil {
		return 400
	}
	multipart := bytes.EqualFold(media.Type, []byte("multipart"))
	if (scoped || multipart) && invitationContentSupport(headers, nil, depth == 0)&unsupportedEncoding != 0 {
		return 415
	}
	if multipart {
		if depth >= descriptionMultipartDepth {
			return 400
		}
		parts, err := body.Multipart()
		if err == nil && parts == nil {
			parts, err = sip.ParseMultipart(body.Bytes(), media)
		}
		if err != nil {
			return 400
		}
		for i := range parts.PartCount() {
			part := parts.PartAt(i)
			if code := s.inspect(part, part.Body(), scoped, depth+1); code != 0 {
				return code
			}
		}
		return 0
	}
	if !scoped {
		return 0
	}
	if !descriptionMediaIs(media, "application", trickleInfoSDPSubtype) {
		return 415
	}
	if s.found {
		return 400
	}
	s.found, s.body = true, bytes.Clone(body.Bytes())
	return 0
}

func newInfoResponse(endpoint *sipforge.Endpoint, in *sipforge.ReceiveContext, code int, managed bool, recv InfoPackageSet) (*sipforge.SendContext, error) {
	reason := ""
	if code == 469 {
		reason = "Bad Info Package"
	}
	out, err := endpoint.NewResponse(in, code, reason)
	if err != nil {
		return nil, err
	}
	if code == 469 {
		err = writeRecvInfo(out.Message(), recv)
	} else if managed && code == 415 {
		err = appendInfoField(out.Message(), "Accept", "application/"+trickleInfoSDPSubtype)
	}
	if err != nil {
		out.Release()
		return nil, err
	}
	return out, nil
}

func appendInfoField(message *sip.Message, name, value string) error {
	row, err := sip.NewGenericHeader([]byte(name), []byte(value))
	if err != nil {
		return err
	}
	return message.AppendHeader(row)
}

type infoWireKey struct {
	dialog sipforge.DialogKey
	branch string
	peer   string
	port   uint16
	cseq   uint32
}

type infoRequestWire struct {
	key     infoWireKey
	managed bool
	body    []byte
}

type infoReplyWire struct {
	code int
	recv InfoPackageSet
}

func infoMessageKey(message *sip.Message, response bool) infoWireKey {
	dialog, cseq, _ := invitationWireIdentity(message, response)
	key := infoWireKey{dialog: dialog, cseq: cseq, branch: strings.ToLower(invitationViaBranch(message))}
	if !response {
		return key
	}
	_, row, _ := message.FindHeaderByType(sip.HeaderVia, 0)
	via, _ := row.Via()
	host := string(via.SentByHost())
	if ip, err := netip.ParseAddr(host); err == nil {
		key.peer = ip.Unmap().String()
	} else {
		key.peer = strings.ToLower(host)
	}
	if port, present := via.SentByPort(); present {
		key.port = port
	} else if bytes.EqualFold(via.Transport(), []byte("TLS")) {
		key.port = sipforge.TransportTLS.Info().DefaultPort
	} else {
		key.port = sipforge.TransportUDP.Info().DefaultPort
	}
	return key
}

func (s *Service) prepareInfoRequestWire(out *sipforge.SendContext) error {
	dialog := out.Dialog()
	if dialog == nil {
		return nil
	}
	defer dialog.Release()
	key := dialog.Info().Key
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return nil
	}
	defer r.release(false)
	message := out.Message()
	r.mu.Lock()
	attempt := r.info.requests[message]
	if attempt != nil {
		attempt.key = infoMessageKey(message, false)
	}
	r.mu.Unlock()
	return nil
}

func (s *Service) guardInfoRequestWire(out *sipforge.SendContext) error {
	message, err := sip.Parse(out.EncodedBytes())
	if err != nil {
		return err
	}
	if _, _, present := message.FindHeaderByName([]byte(recvInfoField), nil, 0); present {
		return fmt.Errorf("%w: encoded INFO request included Recv-Info", sipforge.ErrInvalidTransaction)
	}
	dialog := out.Dialog()
	if dialog == nil {
		return nil
	}
	defer dialog.Release()
	r := s.sessionForWire(sessionKeyFor(dialog.Info().Key))
	if r == nil {
		return nil
	}
	defer r.release(false)
	key := infoMessageKey(message, false)
	r.mu.Lock()
	var expected *infoRequestWire
	for _, candidate := range r.info.requests {
		if candidate.key == key {
			expected = candidate
			break
		}
	}
	current := expected == nil || !expected.managed || r.managedTrickleInfoCurrentLocked(key.dialog, expected.body)
	r.mu.Unlock()
	if !current {
		return sipforge.ErrDialogState
	}
	if expected != nil && expected.managed {
		body, code := inspectTrickleInfoRequest(message)
		if code != 0 || !bytes.Equal(body, expected.body) {
			return fmt.Errorf("%w: encoded INFO changed its package or fragment", ErrInvalidTrickleICE)
		}
	} else if hasTrickleInfoPackage(message) {
		return fmt.Errorf("%w: encoded INFO requires managed Trickle ICE", ErrInvalidTrickleICE)
	}
	return nil
}

func (s *Service) guardInfoResponseWire(out *sipforge.SendContext) error {
	message := out.Message()
	if message.StatusCode() < 200 {
		return nil // An automatic Trying response does not use this final plan.
	}
	key := infoMessageKey(message, true)
	r := s.sessionForWire(sessionKeyFor(key.dialog))
	if r == nil {
		return nil
	}
	defer r.release(false)
	r.mu.Lock()
	expected, found := r.info.replies[key]
	r.mu.Unlock()
	if !found {
		return nil
	}
	message, err := sip.Parse(out.EncodedBytes())
	if err != nil {
		return err
	}
	if message.StatusCode() != expected.code || len(message.Body().Bytes()) != 0 {
		return fmt.Errorf("%w: encoded INFO changed its final response", sipforge.ErrInvalidTransaction)
	}
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if bytes.EqualFold(row.WireName(), []byte(infoPackageField)) {
			return fmt.Errorf("%w: encoded INFO response included a package", sipforge.ErrInvalidTransaction)
		}
	}
	actual, err := parseTrickleWire(message)
	if err != nil {
		return err
	}
	if !sameRecvInfo(actual.recv, expected.recv) {
		return fmt.Errorf("%w: encoded INFO changed its receive set", ErrInvalidTrickleICE)
	}
	return nil
}
