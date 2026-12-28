package event

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

var (
	// ErrMissingEvent identifies an initial SUBSCRIBE with no Event field.
	ErrMissingEvent = errors.New("missing SIP Event field")
	// ErrInvalidSubscribe identifies malformed input to SUBSCRIBE admission.
	ErrInvalidSubscribe = errors.New("invalid initial SIP SUBSCRIBE")
	// ErrImplicitSubscribe identifies a SUBSCRIBE that cannot create a usage
	// for a package with implicit subscriptions only.
	ErrImplicitSubscribe = errors.New("SIP event package requires an existing implicit subscription")
)

// SubscribeVerification provides the Event and any matching notifier
// package as independently owned values. When rejection preparation is
// requested, Response is the owned, unsent rejection on success. The
// caller must send or release it.
type SubscribeVerification struct {
	Event    sip.EventValue
	Package  Package
	Response *sipforge.SendContext
}

// VerifySubscribe checks an initial SUBSCRIBE before accepting a notifier
// usage. Keep in live for the call. Missing or unsupported Event yields
// 489, malformed Event yields 400 and an implicit-only package yields 403
// when prepareRejection requests an owned reply. Verification sends no reply.
func (s *Service) VerifySubscribe(in *sipforge.ReceiveContext, prepareRejection bool) (SubscribeVerification, error) {
	if s == nil || s.endpoint == nil {
		return SubscribeVerification{}, sipforge.ErrEndpointClosed
	}
	if in == nil || !initialSubscribe(in.Message()) {
		return SubscribeVerification{}, ErrInvalidSubscribe
	}

	wireCount := wireEventCount(in.FrameBytes())
	message := in.Message()
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return SubscribeVerification{}, sipforge.ErrEndpointClosed
	}
	verification, code, err := s.checkSubscribeLocked(message, wireCount)
	s.mu.RUnlock()
	if code == 0 || !prepareRejection {
		return verification, err
	}
	out, prepareErr := s.endpoint.NewResponse(in, code, subscribeRejectionReason(code))
	if prepareErr == nil {
		for _, row := range s.subscribeRejectionHeaders(code) {
			prepareErr = out.Message().AppendHeader(row)
			if prepareErr != nil {
				out.Release()
				break
			}
		}
	}
	if prepareErr != nil {
		return verification, errors.Join(err, fmt.Errorf("prepare SUBSCRIBE rejection: %w", prepareErr))
	}
	verification.Response = out
	return verification, err
}

func initialSubscribe(message sipforge.MessageView) bool {
	if message == nil || !message.IsRequest() || string(message.Method().Token()) != "SUBSCRIBE" {
		return false
	}
	var found bool
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if row.Type() != sip.HeaderTo {
			continue
		}
		address, ok := row.Address()
		if !ok || found {
			return false
		}
		if _, tagged := address.Tag(); tagged {
			return false
		}
		found = true
	}
	return found
}

// Check the transaction envelope before treating a missing local tag as
// an out-of-dialog notification.
func untaggedNotifyEnvelope(in *sipforge.ReceiveContext) (sipforge.TransactionKey, bool) {
	message, ok := in.Message().(*sip.Message)
	if !ok {
		return sipforge.TransactionKey{}, false
	}
	frame := in.FrameBytes()
	to, ok := notifySingleton(message, frame, "To", "t").Address()
	if !ok || !uniqueNotifyParameters(to.Parameters()) {
		return sipforge.TransactionKey{}, false
	}
	if _, tagged := to.Tag(); tagged {
		return sipforge.TransactionKey{}, false
	}
	from, ok := notifySingleton(message, frame, "From", "f").Address()
	if !ok || !uniqueNotifyParameters(from.Parameters()) {
		return sipforge.TransactionKey{}, false
	}
	if _, tagged := from.Tag(); !tagged {
		return sipforge.TransactionKey{}, false
	}
	if _, ok := notifySingleton(message, frame, "Call-ID", "i").CallID(); !ok {
		return sipforge.TransactionKey{}, false
	}
	_, method, ok := notifySingleton(message, frame, "CSeq", "").CSeq()
	if !ok || !method.Equal(message.Method()) {
		return sipforge.TransactionKey{}, false
	}
	key, err := in.TransactionKey(sipforge.TransactionServer, method)
	return key, err == nil
}

func notifySingleton(message *sip.Message, frame []byte, name, compact string) sip.Header {
	index, row, ok := message.FindHeaderByName([]byte(name), []byte(compact), 0)
	if !ok {
		return sip.Header{}
	}
	if _, _, extra := message.FindHeaderByName([]byte(name), []byte(compact), index+1); extra {
		return sip.Header{}
	}
	count := wireFieldCount(frame, func(field []byte) bool {
		return bytes.EqualFold(field, []byte(name)) || compact != "" && bytes.EqualFold(field, []byte(compact))
	})
	if count >= 0 && count != 1 {
		return sip.Header{}
	}
	return row
}

func uniqueNotifyParameters(parameters []sip.HeaderParameter) bool {
	if len(parameters) < 2 {
		return true
	}
	names := make(map[string]struct{}, len(parameters))
	for _, parameter := range parameters {
		name := strings.ToLower(string(parameter.Name))
		if _, repeated := names[name]; repeated {
			return false
		}
		names[name] = struct{}{}
	}
	return true
}

func (s *Service) checkSubscribeLocked(message sipforge.MessageView, wireCount int) (SubscribeVerification, int, error) {
	if wireCount > 1 {
		return SubscribeVerification{}, 400, invalidEventField()
	}
	var field sip.EventValue
	found := false
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		name := row.WireName()
		if row.Type() != sip.HeaderEvent && !isEventFieldName(name) {
			continue
		}
		value, ok := row.Event()
		if found || !ok {
			return SubscribeVerification{}, 400, invalidEventField()
		}
		found, field = true, value
	}
	if !found {
		if wireCount == 1 {
			return SubscribeVerification{}, 400, invalidEventField()
		}
		return SubscribeVerification{}, 489, ErrMissingEvent
	}
	if wireCount == 0 {
		return SubscribeVerification{}, 400, invalidEventField()
	}
	pkg, ok := s.packageLocked(string(field.Name))
	if !ok || !pkg.Notifier {
		return SubscribeVerification{Event: field}, 489, ErrUnsupportedPackage
	}
	result := SubscribeVerification{Event: field, Package: clonePackage(pkg)}
	if pkg.ImplicitOnly {
		return result, 403, ErrImplicitSubscribe
	}
	return result, 0, nil
}

func invalidEventField() error {
	return fmt.Errorf("%w: expected one valid Event field", ErrInvalidSubscribe)
}

func isEventFieldName(name []byte) bool {
	return bytes.EqualFold(name, []byte("Event")) || bytes.EqualFold(name, []byte("o"))
}

// wireEventCount distinguishes a missing field from a malformed row omitted
// during SIP parsing. It returns -1 when no source extent is available.
func wireEventCount(frame []byte) int {
	return wireFieldCount(frame, isEventFieldName)
}

func wireFieldCount(frame []byte, matches func([]byte) bool) int {
	return countWireFields(frame, matches, 2)
}

func countWireFields(frame []byte, matches func([]byte) bool, limit int) int {
	_, headers, ok := bytes.Cut(frame, []byte("\n"))
	if !ok {
		return -1
	}
	count := 0
	for len(headers) != 0 {
		var line []byte
		line, headers, _ = bytes.Cut(headers, []byte("\n"))
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 {
			break
		}
		if line[0] == ' ' || line[0] == '\t' {
			continue
		}
		name, _, colon := bytes.Cut(line, []byte(":"))
		if colon && matches(bytes.TrimRight(name, " \t")) {
			count++
			if limit > 0 && count == limit {
				break
			}
		}
	}
	return count
}

func subscribeRejectionReason(code int) string {
	if code == 489 {
		return "Bad Event"
	}
	return ""
}

func (s *Service) receiveSubscribe(in *sipforge.ReceiveContext) bool {
	if !initialSubscribe(in.Message()) {
		return false
	}
	if field, ok := notifyEventField(in.Message(), wireEventCount(in.FrameBytes())); ok {
		s.mu.RLock()
		pkg, known := s.packageLocked(string(field.Name))
		implicit := !s.closed && known && pkg.Notifier && pkg.ImplicitOnly
		s.mu.RUnlock()
		if implicit {
			return s.rejectSubscribe(in, 403)
		}
	}
	if onSubscribe := s.options.OnSubscribe; onSubscribe != nil && onSubscribe(s, in) {
		return true
	}
	_, err := s.VerifySubscribe(in, false)
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, ErrMissingEvent), errors.Is(err, ErrUnsupportedPackage):
		return s.rejectSubscribe(in, 489)
	case errors.Is(err, ErrInvalidSubscribe):
		return s.rejectSubscribe(in, 400)
	case errors.Is(err, ErrImplicitSubscribe):
		return s.rejectSubscribe(in, 403)
	default:
		return false
	}
}

func (s *Service) subscribeRejectionHeaders(code int) []sip.Header {
	if code != 489 {
		return nil
	}
	names := s.AllowEvents()
	if len(names) == 0 {
		return nil
	}
	items := make([][]byte, len(names))
	for i, name := range names {
		items[i] = []byte(name)
	}
	row, err := sip.NewAllowEventsHeader(items...)
	if err != nil {
		return nil
	}
	return []sip.Header{row}
}

func (s *Service) rejectSubscribe(in *sipforge.ReceiveContext, code int) bool {
	// Reserve the final atomically with the server transaction so matching
	// retransmissions cannot race registration and the first receive.
	ctx, cancel := context.WithTimeout(context.Background(), s.endpoint.TransactionTimers().TD)
	_, pending, err := s.endpoint.RespondStateful(ctx, in, code, subscribeRejectionReason(code),
		s.subscribeRejectionHeaders(code), nil, sipforge.StatefulResponseOptions{
			ValidateResponse: verifySubscriptionResponseHeaders,
			OnEvent: func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
				if event.Kind == sipforge.TransactionTransportFailure {
					retireUnansweredNotify(tx)
				}
				if event.Kind == sipforge.TransactionTransmit && event.StatusCode >= 200 ||
					event.Kind == sipforge.TransactionTransportFailure ||
					event.State == sipforge.TransactionTerminated || event.State == sipforge.TransactionDestroyed {
					cancel()
				}
			},
		})
	if err != nil || !pending {
		cancel()
	}
	return !errors.Is(err, sipforge.ErrTransactionsDisabled)
}
