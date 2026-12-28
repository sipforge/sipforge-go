package invite

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// ReliabilityPolicy controls 100rel negotiation for an INVITE session.
type ReliabilityPolicy uint8

const (
	ReliabilityDisabled  ReliabilityPolicy = iota // Use ordinary provisional responses.
	ReliabilitySupported                          // Support reliability when required by the peer.
	ReliabilityRequired                           // Require negotiated reliability for eligible progress.
)

const reliabilityOption = "100rel"

// EnableReliableProgress advertises 100rel and PRACK on the service endpoint.
// Call it before opening sessions that use a supporting or requiring policy.
// It is safe to call concurrently and repeatedly.
func (s *Service) EnableReliableProgress() error {
	if s == nil || s.endpoint == nil {
		return sipforge.ErrEndpointClosed
	}
	method, _ := sip.BorrowMethod([]byte("PRACK"))
	if err := s.endpoint.AddExtensionCapability([]byte(reliabilityOption), method); err != nil {
		return err
	}
	s.reliableEnabled.Store(true)
	return nil
}

func (s *Service) validateReliability(policy ReliabilityPolicy) error {
	if policy > ReliabilityRequired {
		return fmt.Errorf("%w: invalid reliable progress policy", sipforge.ErrInvalidTransaction)
	}
	if policy != ReliabilityDisabled && !s.reliableEnabled.Load() {
		return fmt.Errorf("%w: reliable progress requires endpoint initialization", sipforge.ErrDialogState)
	}
	return nil
}

func serverReliability(policy ReliabilityPolicy, message sipforge.MessageView) (reliable bool, reject int) {
	requiredByPeer := hasReliableToken(message, sip.HeaderRequire, reliabilityOption)
	if policy == ReliabilityRequired && !hasReliableToken(message, sip.HeaderSupported, reliabilityOption) {
		return false, 421
	}
	if policy == ReliabilityDisabled && requiredByPeer {
		return false, 420
	}
	return policy == ReliabilityRequired || requiredByPeer, 0
}

func reliableMethod(method sip.Method) bool {
	return bytes.Equal(method.Token(), []byte("PRACK"))
}

func hasReliableToken(message sipforge.MessageView, kind sip.HeaderType, token string) bool {
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if row.Type() != kind {
			continue
		}
		values, _ := row.ListValues()
		for _, value := range values {
			if matchesReliableToken(kind, value, token) {
				return true
			}
		}
	}
	return false
}

func applyInviteReliability(message *sip.Message, policy ReliabilityPolicy) error {
	return errors.Join(
		setReliableToken(message, sip.HeaderSupported, "Supported", reliabilityOption, policy != ReliabilityDisabled),
		setReliableToken(message, sip.HeaderRequire, "Require", reliabilityOption, policy == ReliabilityRequired),
		setReliableToken(message, sip.HeaderAllow, "Allow", "PRACK", policy != ReliabilityDisabled),
	)
}

func setReliableToken(message *sip.Message, kind sip.HeaderType, name, token string, present bool) error {
	for i := message.HeaderCount() - 1; i >= 0; i-- {
		row, _ := message.HeaderAt(i)
		if row.Type() != kind {
			continue
		}
		values, _ := row.ListValues()
		filtered := make([][]byte, 0, len(values))
		for _, value := range values {
			if !matchesReliableToken(kind, value, token) {
				filtered = append(filtered, value)
			}
		}
		if len(filtered) == len(values) {
			continue
		}
		if len(filtered) == 0 {
			if _, _, err := message.RemoveHeaderByType(kind, i); err != nil {
				return err
			}
			continue
		}
		replacement, _, err := sip.ParseHeaderValue(row.WireName(), bytes.Join(filtered, []byte(", ")))
		if err != nil {
			return err
		}
		if err := message.ReplaceHeader(i, replacement); err != nil {
			return err
		}
	}
	if !present {
		return nil
	}
	row, _, err := sip.ParseHeaderValue([]byte(name), []byte(token))
	if err != nil {
		return err
	}
	return message.AppendHeader(row)
}

func matchesReliableToken(kind sip.HeaderType, value []byte, token string) bool {
	if kind == sip.HeaderAllow {
		return string(value) == token
	}
	return strings.EqualFold(string(value), token)
}
