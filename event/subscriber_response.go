package event

import (
	"context"
	"errors"
	"iter"
	"mime"
	"strconv"
	"strings"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func (s *Service) respondUnmatchedNotify(in *sipforge.ReceiveContext, code int) bool {
	if code == 0 {
		return false
	}
	if tx := in.Transaction(); tx != nil {
		if s.sendNotifyResponse(in, tx, NotifyResponse{StatusCode: code, Headers: s.subscribeRejectionHeaders(code)}, sip.Header{}) {
			// The attached transaction belongs to another usage. Bound an
			// unanswered send without shortening an eventual final's replay.
			scheduleUnansweredNotify(tx, s.endpoint.TransactionTimers().TD)
		}
		return true
	}
	_, _, err := s.endpoint.RespondStateful(context.Background(), in, code, subscribeRejectionReason(code),
		s.subscribeRejectionHeaders(code), nil, sipforge.StatefulResponseOptions{
			ValidateResponse: verifySubscriptionResponseHeaders,
			OnEvent: func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
				if event.Kind == sipforge.TransactionTransportFailure {
					retireUnansweredNotify(tx)
				}
			},
		})
	return !errors.Is(err, sipforge.ErrTransactionsDisabled)
}

func (s *Service) sendNotifyResponse(in *sipforge.ReceiveContext, tx *sipforge.Transaction, response NotifyResponse, contact sip.Header) bool {
	out, err := s.prepareNotifyResponse(in, response, contact)
	if err != nil {
		out, err = s.endpoint.NewResponse(in, 500, "")
	}
	if err == nil {
		result, pending, sendErr := tx.SendResponseWithOptions(context.Background(), out, sipforge.ServerResponseOptions{
			ValidateResponse: verifySubscriptionResponseHeaders,
		})
		if sendErr == nil && result.Err == nil {
			return pending
		}
		if sendErr != nil {
			out.Release()
		}
	}
	retireUnansweredNotify(tx)
	return false
}

func verifySubscriptionResponseHeaders(message sipforge.MessageView) error {
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		name := strings.ToLower(string(row.WireName()))
		if name == "event" || name == "o" || name == "subscription-state" {
			return sipforge.ErrInvalidTransaction
		}
	}
	return nil
}

func retireUnansweredNotify(tx *sipforge.Transaction) {
	scheduleUnansweredNotify(tx, time.Nanosecond)
}

func scheduleUnansweredNotify(tx *sipforge.Transaction, delay time.Duration) {
	if err := tx.TerminateUnansweredAfter(delay, 500); errors.Is(err, sipforge.ErrEndpointCapacity) {
		_ = tx.TerminateUnansweredAfter(0, 500)
	}
}

func (s *Service) prepareNotifyResponse(in *sipforge.ReceiveContext, response NotifyResponse, contact sip.Header) (*sipforge.SendContext, error) {
	reason := response.Reason
	if reason == "" {
		reason = subscribeRejectionReason(response.StatusCode)
	}
	out, err := s.endpoint.NewResponse(in, response.StatusCode, reason)
	if err != nil {
		return nil, err
	}
	message := out.Message()
	if contact.Type() == sip.HeaderContact {
		err = message.AppendHeader(contact)
	}
	for _, header := range response.Headers {
		if err != nil {
			break
		}
		switch strings.ToLower(string(header.WireName())) {
		case "event", "o", "subscription-state", "from", "f", "to", "t", "call-id", "i", "via", "v",
			"cseq", "record-route", "contact", "m", "content-length", "l", "content-type", "c":
			continue
		}
		err = message.AppendHeader(header)
	}
	if err == nil && response.Body != nil && notifyAllowsBody(in.Message(), response.Body.MediaType()) {
		err = message.SetBody(response.Body)
	}
	if err != nil {
		out.Release()
		return nil, err
	}
	return out, nil
}

func notifyAllowsBody(message sipforge.MessageView, media sip.MediaType) bool {
	return notifyBodyAllowed(acceptRows(message), media)
}

func acceptRows(message sipforge.MessageView) []sip.Header {
	var rows []sip.Header
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if row.Type() == sip.HeaderAccept {
			rows = append(rows, row)
		}
	}
	return rows
}

func notifyBodyAllowed(rows []sip.Header, media sip.MediaType) bool {
	quality, _ := notifyMediaPreference(rows, media, true)
	return quality > 0
}

// NotifyFormat describes an outgoing representation and whether wildcard
// Accept media ranges may make it eligible.
type NotifyFormat struct {
	Media         sip.MediaType
	AllowWildcard bool
}

// SelectNotifyMedia selects the available format with the best applicable
// quality. The most specific matching range supplies each format's weight.
// Equal weights use the selected ranges' offer order, then format order.
// When Accept is absent, the first available format is the default.
// The returned media fields borrow the supplied formats.
func SelectNotifyMedia(rows []sip.Header, formats []NotifyFormat) (sip.MediaType, bool) {
	if len(formats) == 0 {
		return sip.MediaType{}, false
	}
	if len(rows) == 0 {
		return formats[0].Media, true
	}
	var selected sip.MediaType
	bestQuality, bestOrder := 0.0, 0
	for _, format := range formats {
		quality, order := notifyMediaPreference(rows, format.Media, format.AllowWildcard)
		if quality > bestQuality || quality > 0 && quality == bestQuality && order < bestOrder {
			selected, bestQuality, bestOrder = format.Media, quality, order
		}
	}
	return selected, bestQuality > 0
}

func notifyMediaPreference(rows []sip.Header, media sip.MediaType, wildcard bool) (quality float64, order int) {
	if len(media.Type) == 0 || len(media.Subtype) == 0 {
		return 0, 0
	}
	major := strings.ToLower(string(media.Type))
	actual := major + "/" + strings.ToLower(string(media.Subtype))
	bestType, bestParameters, position := -1, 0, 0
	for _, row := range rows {
		// Header.Value retains entries beyond the typed list's snapshot limit.
		for entry := range splitNotifyAccept(string(row.Value()), ',') {
			position++
			mediaText, qualityText := notifyAcceptMedia(entry)
			mediaRange, params, err := mime.ParseMediaType(compactNotifyMediaType(mediaText))
			if err != nil {
				continue
			}
			var specificity int
			switch mediaRange {
			case actual:
				specificity = 2
			case major + "/*":
				specificity = 1
			case "*/*":
			default:
				continue
			}
			if !wildcard && specificity < 2 {
				continue
			}
			q := 1.0
			if qualityText != "" {
				q, err = strconv.ParseFloat(qualityText, 64)
				if err != nil || !(q >= 0 && q <= 1) {
					continue
				}
			}
			parameters := len(params)
			if !notifyMediaParametersMatch(media, params) {
				continue
			}
			if specificity > bestType || specificity == bestType &&
				(parameters > bestParameters || parameters == bestParameters && q > quality) {
				bestType, bestParameters, quality, order = specificity, parameters, q, position
			}
		}
	}
	return quality, order
}

// A q parameter ends the media range. Subsequent accept extensions do not
// constrain the representation. The SIP header parser has validated the row.
func notifyAcceptMedia(entry string) (media, quality string) {
	offset := 0
	for parameter := range splitNotifyAccept(entry, ';') {
		key, value, hasValue := strings.Cut(parameter, "=")
		if offset > 0 && hasValue && strings.EqualFold(strings.TrimSpace(key), "q") {
			return entry[:offset-1], strings.Trim(strings.TrimSpace(value), "\"")
		}
		offset += len(parameter) + 1
	}
	return entry, ""
}

func compactNotifyMediaType(value string) string {
	media, _, _ := strings.Cut(value, ";")
	major, minor, ok := strings.Cut(media, "/")
	if !ok {
		return value
	}
	// SIP permits whitespace around the slash. MIME expects adjacent tokens.
	return strings.TrimSpace(major) + "/" + strings.TrimSpace(minor) + value[len(media):]
}

func splitNotifyAccept(value string, delimiter byte) iter.Seq[string] {
	return func(yield func(string) bool) {
		quoted, escaped := false, false
		start := 0
		for i := range len(value) {
			if escaped {
				escaped = false
				continue
			}
			switch value[i] {
			case '"':
				quoted = !quoted
			case '\\':
				escaped = quoted
			case delimiter:
				if !quoted {
					if !yield(value[start:i]) {
						return
					}
					start = i + 1
				}
			}
		}
		yield(value[start:])
	}
}

func notifyMediaParametersMatch(media sip.MediaType, params map[string]string) bool {
	for _, parameter := range media.Parameters {
		name := strings.ToLower(string(parameter.Name))
		if value, ok := params[name]; ok && value == string(parameter.Value) {
			delete(params, name)
		}
	}
	return len(params) == 0
}
