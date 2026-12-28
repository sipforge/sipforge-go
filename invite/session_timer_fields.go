package invite

import (
	"bytes"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const timerOption = "timer"

type timerFields struct {
	supported, required bool
	minimum, interval   time.Duration
	refresher           SessionRefresher
}

func parseTimerFields(message sipforge.MessageView) (timerFields, error) {
	var fields timerFields
	if message == nil {
		return fields, fmt.Errorf("%w: missing timer message", ErrInvalidSessionTimer)
	}
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		name := row.WireName()
		switch {
		case isTimerIntervalName(name):
			if fields.interval != 0 {
				return timerFields{}, fmt.Errorf("%w: repeated Session-Expires", ErrInvalidSessionTimer)
			}
			interval, refresher, ok := parseTimerInterval(row.Value(), true)
			if !ok {
				return timerFields{}, fmt.Errorf("%w: malformed Session-Expires", ErrInvalidSessionTimer)
			}
			fields.interval, fields.refresher = interval, refresher
		case bytes.EqualFold(name, []byte("Min-SE")):
			if fields.minimum != 0 {
				return timerFields{}, fmt.Errorf("%w: repeated Min-SE", ErrInvalidSessionTimer)
			}
			minimum, _, ok := parseTimerInterval(row.Value(), false)
			if !ok {
				return timerFields{}, fmt.Errorf("%w: malformed Min-SE", ErrInvalidSessionTimer)
			}
			fields.minimum = minimum
		case isTimerSupportedName(name):
			fields.supported = fields.supported || hasTimerOption(row.Value())
		case bytes.EqualFold(name, []byte("Require")):
			fields.required = fields.required || hasTimerOption(row.Value())
		}
	}
	return fields, nil
}

func isTimerIntervalName(name []byte) bool {
	return bytes.EqualFold(name, []byte("Session-Expires")) || bytes.EqualFold(name, []byte("x"))
}

func isTimerSupportedName(name []byte) bool {
	return bytes.EqualFold(name, []byte("Supported")) || bytes.EqualFold(name, []byte("k"))
}

func hasTimerOption(value []byte) bool {
	for entry := range bytes.SplitSeq(value, []byte(",")) {
		if bytes.EqualFold(bytes.Trim(entry, " \t"), []byte(timerOption)) {
			return true
		}
	}
	return false
}

func hasTimerHeaderOption(message sipforge.MessageView, kind sip.HeaderType) bool {
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if (row.Type() == kind || kind == sip.HeaderSupported && isTimerSupportedName(row.WireName())) && hasTimerOption(row.Value()) {
			return true
		}
	}
	return false
}

func parseTimerInterval(value []byte, sessionExpires bool) (time.Duration, SessionRefresher, bool) {
	digits, rest, more := bytes.Cut(value, []byte(";"))
	seconds, err := strconv.ParseUint(string(bytes.Trim(digits, " \t")), 10, 32)
	if err != nil || seconds == 0 || (!sessionExpires && seconds < uint64(defaultTimerMinimum/time.Second)) {
		return 0, SessionRefresherOpen, false
	}
	// A positive proposal below the floor is valid syntax. Negotiation can
	// return 422 with the acceptable minimum.
	refresher := SessionRefresherOpen
	seen := make(map[string]struct{})
	for more {
		rest = bytes.TrimLeft(rest, " \t")
		end := bytes.IndexAny(rest, " \t=;")
		if end < 0 {
			end = len(rest)
		}
		name := rest[:end]
		if !validTimerToken(name) {
			return 0, SessionRefresherOpen, false
		}
		key := strings.ToLower(string(name))
		if _, duplicate := seen[key]; duplicate {
			return 0, SessionRefresherOpen, false
		}
		seen[key] = struct{}{}
		rest = bytes.TrimLeft(rest[end:], " \t")
		var parameter []byte
		if len(rest) != 0 && rest[0] == '=' {
			parameter, rest = takeTimerParameterValue(bytes.TrimLeft(rest[1:], " \t"))
			if len(parameter) == 0 {
				return 0, SessionRefresherOpen, false
			}
		}
		if sessionExpires && key == "refresher" {
			switch {
			case bytes.EqualFold(parameter, []byte("uac")):
				refresher = SessionRefresherRequester
			case bytes.EqualFold(parameter, []byte("uas")):
				refresher = SessionRefresherResponder
			default:
				return 0, SessionRefresherOpen, false
			}
		}
		rest = bytes.TrimLeft(rest, " \t")
		more = len(rest) != 0
		if more {
			if rest[0] != ';' {
				return 0, SessionRefresherOpen, false
			}
			rest = rest[1:]
		}
	}
	return time.Duration(seconds) * time.Second, refresher, true
}

func validTimerToken(token []byte) bool {
	// SIP methods and generic parameter names and values use the same token grammar.
	_, err := sip.BorrowMethod(token)
	return err == nil
}

func takeTimerParameterValue(value []byte) (parameter, rest []byte) {
	if len(value) != 0 && value[0] == '"' {
		for i := 1; i < len(value); i++ {
			b := value[i]
			switch {
			case b == '"':
				if utf8.Valid(value[1:i]) {
					return value[:i+1], value[i+1:]
				}
				return nil, nil
			case b == '\\':
				i++
				if i == len(value) || value[i] == '\r' || value[i] == '\n' || value[i] > 0x7f {
					return nil, nil
				}
			case b < 0x20 && b != '\t', b == 0x7f:
				return nil, nil
			}
		}
		return nil, nil
	}
	raw, _, _ := bytes.Cut(value, []byte(";"))
	parameter = bytes.TrimRight(raw, " \t")
	if !validTimerToken(parameter) {
		if len(parameter) < 3 || parameter[0] != '[' || parameter[len(parameter)-1] != ']' {
			return nil, nil
		}
		addr, err := netip.ParseAddr(string(parameter[1 : len(parameter)-1]))
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return nil, nil
		}
	}
	// Leave the separator for the caller so an empty next parameter fails.
	return parameter, value[len(raw):]
}

func writeTimerFields(message *sip.Message, fields timerFields) error {
	if message == nil || !validTimerDuration(fields.minimum) || !validTimerDuration(fields.interval) ||
		fields.refresher > SessionRefresherResponder ||
		(fields.interval == 0 && fields.refresher != SessionRefresherOpen) {
		return fmt.Errorf("%w: invalid timer fields", ErrInvalidSessionTimer)
	}
	for i := message.HeaderCount() - 1; i >= 0; i-- {
		row, _ := message.HeaderAt(i)
		name := row.WireName()
		switch {
		case isTimerIntervalName(name), bytes.EqualFold(name, []byte("Min-SE")):
			if _, _, err := message.RemoveHeaderByType(row.Type(), i); err != nil {
				return err
			}
		case isTimerSupportedName(name), bytes.EqualFold(name, []byte("Require")):
			if err := removeTimerOption(message, i, row); err != nil {
				return err
			}
		}
	}
	if fields.supported {
		if err := appendTimerOption(message, "Supported"); err != nil {
			return err
		}
	}
	if fields.required {
		if err := appendTimerOption(message, "Require"); err != nil {
			return err
		}
	}
	if fields.minimum != 0 {
		row, err := sip.NewGenericUintHeader([]byte("Min-SE"), uint64(fields.minimum/time.Second))
		if err != nil {
			return err
		}
		if err := message.AppendHeader(row); err != nil {
			return err
		}
	}
	if fields.interval == 0 {
		return nil
	}
	value := strconv.AppendInt(nil, int64(fields.interval/time.Second), 10)
	switch fields.refresher {
	case SessionRefresherRequester:
		value = append(value, ";refresher=uac"...)
	case SessionRefresherResponder:
		value = append(value, ";refresher=uas"...)
	}
	row, err := sip.NewGenericHeader([]byte("Session-Expires"), value)
	if err != nil {
		return err
	}
	return message.AppendHeader(row)
}

func validTimerDuration(duration time.Duration) bool {
	return duration == 0 || (duration >= defaultTimerMinimum && duration%time.Second == 0 &&
		duration/time.Second <= maxSessionTimerSeconds)
}

func appendTimerOption(message *sip.Message, name string) error {
	row, _, err := sip.ParseHeaderValue([]byte(name), []byte(timerOption))
	if err != nil {
		return err
	}
	return message.AppendHeader(row)
}

func removeTimerOption(message *sip.Message, index int, row sip.Header) error {
	value := row.Value()
	if !hasTimerOption(value) {
		return nil
	}
	var others [][]byte
	for entry := range bytes.SplitSeq(value, []byte(",")) {
		entry = bytes.Trim(entry, " \t")
		if !bytes.EqualFold(entry, []byte(timerOption)) {
			others = append(others, entry)
		}
	}
	if len(others) == 0 {
		_, _, err := message.RemoveHeaderByType(row.Type(), index)
		return err
	}
	replacement, _, err := sip.ParseHeaderValue(row.WireName(), bytes.Join(others, []byte(", ")))
	if err != nil {
		return err
	}
	parsed, _ := replacement.ListValues()
	if len(parsed) != len(others) {
		// A generic row preserves unrelated options beyond the typed list's limit.
		replacement, err = sip.NewGenericListHeader(row.WireName(), others)
		if err != nil {
			return err
		}
	}
	return message.ReplaceHeader(index, replacement)
}
