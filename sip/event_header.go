package sip

import (
	"bytes"
	"errors"
	"math"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/text"
)

const (
	// HeaderEvent identifies one event package in a SUBSCRIBE or NOTIFY.
	HeaderEvent HeaderType = HeaderType(messageHeaderEvent)
	// HeaderSubscriptionState identifies the reported state in a NOTIFY.
	HeaderSubscriptionState HeaderType = HeaderType(messageHeaderSubscriptionState)
	// HeaderAllowEvents identifies an ordered list of supported event packages.
	HeaderAllowEvents HeaderType = HeaderType(messageHeaderAllowEvents)
)

// EventValue is an owned snapshot of one Event field. ID is nil when absent.
// Parameters contains extension parameters in their original order.
type EventValue struct {
	Name       []byte
	ID         []byte
	Parameters []HeaderParameter
}

// SubscriptionStateValue is an owned snapshot of one Subscription-State
// field. Reason is nil when absent. The presence flags distinguish omitted
// intervals from explicit zeroes.
type SubscriptionStateValue struct {
	State, Reason             []byte
	Expires, RetryAfter       uint32
	HasExpires, HasRetryAfter bool
	Parameters                []HeaderParameter
}

// NewEventHeader constructs an independent Event field. Name is the package
// and any dot-separated templates. A non-nil ID must be a SIP token.
func NewEventHeader(value EventValue) (Header, error) {
	if !validEventName(value.Name) {
		return Header{}, errors.New("invalid SIP event name")
	}
	wire := bytes.Clone(value.Name)
	if value.ID != nil {
		if !validMessageToken(value.ID) {
			return Header{}, errors.New("invalid SIP event ID")
		}
		wire = append(wire, ";id="...)
		wire = append(wire, value.ID...)
	}
	return newEventEntityHeader(messageHeaderEvent, wire, value.Parameters)
}

// NewSubscriptionStateHeader constructs an independent Subscription-State
// field. State and any supplied Reason are SIP tokens.
func NewSubscriptionStateHeader(value SubscriptionStateValue) (Header, error) {
	if !validMessageToken(value.State) {
		return Header{}, errors.New("invalid SIP subscription state")
	}
	wire := bytes.Clone(value.State)
	if value.Reason != nil {
		if !validMessageToken(value.Reason) {
			return Header{}, errors.New("invalid SIP subscription state reason")
		}
		wire = append(wire, ";reason="...)
		wire = append(wire, value.Reason...)
	}
	if value.HasExpires {
		wire = append(wire, ";expires="...)
		wire = strconv.AppendUint(wire, uint64(value.Expires), 10)
	}
	if value.HasRetryAfter {
		wire = append(wire, ";retry-after="...)
		wire = strconv.AppendUint(wire, uint64(value.RetryAfter), 10)
	}
	return newEventEntityHeader(messageHeaderSubscriptionState, wire, value.Parameters)
}

// NewAllowEventsHeader constructs an independent ordered list of one or more
// event names. An endpoint with no event packages can omit the field.
func NewAllowEventsHeader(tokens ...[]byte) (Header, error) {
	for _, token := range tokens {
		if !validEventName(token) {
			return Header{}, errors.New("invalid SIP event name")
		}
	}
	return newEventEntityHeader(messageHeaderAllowEvents, bytes.Join(tokens, []byte(", ")), nil)
}

func newEventEntityHeader(kind messageHeaderKind, wire []byte, extensions []HeaderParameter) (Header, error) {
	for _, param := range extensions {
		if !validMessageToken(param.Name) || eventParameter(kind, param.Name) != eventExtension {
			return Header{}, errors.New("invalid SIP event extension parameter name")
		}
		wire = append(wire, ';')
		wire = append(wire, param.Name...)
		if param.HasValue {
			value, rest, err := takeRoutingParameterValue(param.Value)
			if err != nil || len(rest) != 0 || !bytes.Equal(param.Value, value) {
				return Header{}, errors.New("invalid SIP event extension parameter value")
			}
			wire = append(wire, '=')
			wire = append(wire, value...)
		} else if len(param.Value) != 0 {
			return Header{}, errors.New("SIP event parameter value requires HasValue")
		}
	}
	row, err := borrowMessageHeaderValue([]byte(entityHeaderName(kind)), wire)
	if err != nil {
		return Header{}, err
	}
	if err := parseEntityHeader(&row, nil); err != nil {
		return Header{}, err
	}
	return Header(row), nil
}

// Event returns an independent snapshot of a typed Event field.
func (h Header) Event() (EventValue, bool) {
	if h.kind != messageHeaderEvent || h.entity == nil {
		return EventValue{}, false
	}
	value := EventValue{Name: cloneURIBytes(h.entity.eventToken)}
	for _, param := range h.entity.parameters {
		if eventParameter(h.kind, param.name) == eventID {
			value.ID = cloneURIBytes(param.value)
		} else {
			value.Parameters = append(value.Parameters, snapshotEventParameter(param))
		}
	}
	return value, true
}

// SubscriptionState returns an independent snapshot of a typed
// Subscription-State field.
func (h Header) SubscriptionState() (SubscriptionStateValue, bool) {
	if h.kind != messageHeaderSubscriptionState || h.entity == nil {
		return SubscriptionStateValue{}, false
	}
	value := SubscriptionStateValue{State: cloneURIBytes(h.entity.eventToken)}
	for _, param := range h.entity.parameters {
		switch eventParameter(h.kind, param.name) {
		case subscriptionReason:
			value.Reason = cloneURIBytes(param.value)
		case subscriptionExpires:
			n, _ := parseURIUint(param.value, math.MaxUint32)
			value.Expires, value.HasExpires = uint32(n), true
		case subscriptionRetryAfter:
			n, _ := parseURIUint(param.value, math.MaxUint32)
			value.RetryAfter, value.HasRetryAfter = uint32(n), true
		default:
			value.Parameters = append(value.Parameters, snapshotEventParameter(param))
		}
	}
	return value, true
}

func snapshotEventParameter(param routingParameter) HeaderParameter {
	return HeaderParameter{
		Name: cloneURIBytes(param.name), Value: cloneURIBytes(param.value), HasValue: param.hasValue,
	}
}

func validEventName(name []byte) bool {
	for part := range bytes.SplitSeq(name, []byte(".")) {
		if !validMessageToken(part) {
			return false
		}
	}
	return true
}

type eventParam uint8

const (
	eventExtension eventParam = iota
	eventID
	subscriptionReason
	subscriptionExpires
	subscriptionRetryAfter
)

func eventParameter(kind messageHeaderKind, name []byte) eventParam {
	if kind == messageHeaderEvent {
		if text.CompareFold(name, []byte("id")) == 0 {
			return eventID
		}
		return eventExtension
	}
	switch {
	case text.CompareFold(name, []byte("reason")) == 0:
		return subscriptionReason
	case text.CompareFold(name, []byte("expires")) == 0:
		return subscriptionExpires
	case text.CompareFold(name, []byte("retry-after")) == 0:
		return subscriptionRetryAfter
	default:
		return eventExtension
	}
}

func parseEventEntity(kind messageHeaderKind, value []byte, dst *entityHeaderValue) error {
	token, rest := takeMessageMediaToken(value)
	if !validMessageToken(token) || kind == messageHeaderEvent && !validEventName(token) {
		return errors.New("invalid SIP event name or subscription state")
	}
	if err := parseRoutingParametersInto(rest, &dst.parameters); err != nil {
		return err
	}
	if err := validateRoutingParameters(dst.parameters); err != nil {
		return err
	}
	for _, param := range dst.parameters {
		switch eventParameter(kind, param.name) {
		case eventID, subscriptionReason:
			if !param.hasValue || !validMessageToken(param.value) {
				return errors.New("invalid SIP event ID or subscription state reason")
			}
		case subscriptionExpires, subscriptionRetryAfter:
			if _, ok := parseURIUint(param.value, math.MaxUint32); !param.hasValue || !ok {
				return errors.New("invalid SIP subscription state interval")
			}
		default:
			if err := validateEntityGenericParameter(param); err != nil {
				return err
			}
		}
	}
	dst.eventToken = token
	return nil
}
