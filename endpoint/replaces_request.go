package endpoint

import (
	"bytes"
	"errors"
	"slices"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ErrInvalidReplacementRequest identifies an invalid URI-derived replacement
// INVITE. The send operation's usual ownership rules apply.
var ErrInvalidReplacementRequest = errors.New("invalid SIP replacement request")

// ErrUnsupportedRequestExtension identifies a required option tag missing
// from the local endpoint's Supported capability.
var ErrUnsupportedRequestExtension = errors.New("unsupported required SIP extension")

const replacementOptionsPerRow = 32

func projectReplacementURI(message *sip.Message) (bool, error) {
	if message.Method().Kind() != sip.MethodInvite {
		return false, nil
	}
	_, to, _ := message.FindHeaderByType(sip.HeaderTo, 0)
	recipient, _ := to.Address()
	if _, tagged := recipient.Tag(); tagged {
		return false, nil
	}
	target := message.RequestURI()
	uri, ok := target.AsSIPURI()
	if !ok {
		return false, nil
	}
	components := uri.Components()
	var values, requirements [][]byte
	for _, header := range components.Headers {
		switch {
		case text.CompareFold(header.Name, []byte("Replaces")) == 0:
			values = append(values, header.Value)
		case text.CompareFold(header.Name, []byte("Require")) == 0:
			requirements = append(requirements, header.Value)
		}
	}
	if len(values) == 0 {
		return false, nil
	}
	if len(values) != 1 || !replacementURIMethod(components.Parameters) {
		return false, ErrInvalidReplacementRequest
	}
	if _, err := sip.ParseReplaces(values[0]); err != nil {
		return false, &logging.OwnedError{Primary: ErrInvalidReplacementRequest, Secondary: err}
	}
	row, err := sip.NewGenericHeader([]byte("Replaces"), values[0])
	if err != nil {
		return false, &logging.OwnedError{Primary: ErrInvalidReplacementRequest, Secondary: err}
	}
	if err := message.AppendHeader(row); err != nil {
		return false, err
	}
	for _, value := range requirements {
		if !walkRequiredOptions(value, nil) {
			return false, ErrInvalidReplacementRequest
		}
		if err := writeReplacementRequirements(message, -1, value); err != nil {
			return false, err
		}
	}
	return true, message.SetRequestURI(target.CloneRequestTarget())
}

func replacementURIMethod(parameters []sip.SIPURIParameter) bool {
	found := false
	for _, parameter := range parameters {
		if text.CompareFold(parameter.Name, []byte("method")) != 0 {
			continue
		}
		if found || !parameter.HasValue || !bytes.Equal(parameter.Value, []byte("INVITE")) {
			return false
		}
		found = true
	}
	return true
}

func walkRequiredOptions(value []byte, accept func([]byte) bool) bool {
	for item := range bytes.SplitSeq(value, []byte(",")) {
		item = bytes.Trim(item, " \t")
		if _, err := sip.BorrowMethod(item); err != nil || accept != nil && !accept(item) {
			return false
		}
	}
	return true
}

// Keep each typed row within the codec's option-list limit. Every option
// remains visible both to session policy and to a receiver using the codec.
func writeReplacementRequirements(message *sip.Message, replaceAt int, value []byte) error {
	for items := range slices.Chunk(bytes.Split(value, []byte(",")), replacementOptionsPerRow) {
		value := bytes.Join(items, []byte(","))
		row, used, err := sip.ParseHeaderValue([]byte("Require"), value)
		if err != nil || used != len(value) {
			return ErrInvalidReplacementRequest
		}
		if replaceAt >= 0 {
			err = message.ReplaceHeader(replaceAt, row)
			replaceAt = -1
		} else {
			err = message.AppendHeader(row)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Endpoint) validateURIReplacement(out *SendContext) error {
	message := out.Message()
	if !message.IsRequest() || message.Method().Kind() != sip.MethodInvite {
		if out.shared.uriReplacement {
			return ErrInvalidReplacementRequest
		}
		return nil
	}
	if out.shared.forwardRequest != nil {
		return nil
	}
	replaces, found, err := replacesRequestField(message, nil)
	if !out.shared.uriReplacement {
		if found && err == nil && e.replacesWrongEarlyRecipient(replaces) {
			return ErrInvalidReplacementRequest
		}
		return nil
	}
	if !found || err != nil {
		return ErrInvalidReplacementRequest
	}
	address, ok := message.RequestURI().AsSIPURI()
	if !ok || len(address.Components().Headers) != 0 {
		return ErrInvalidReplacementRequest
	}
	if _, hasMethod := address.Parameter("method"); hasMethod {
		return ErrInvalidReplacementRequest
	}
	if err := validateReplacementInviteEnvelope(message); err != nil {
		return &logging.OwnedError{Primary: ErrInvalidReplacementRequest, Secondary: err}
	}
	if e.replacesWrongEarlyRecipient(replaces) {
		return ErrInvalidReplacementRequest
	}
	supported, _ := e.capability(sip.HeaderSupported)
	items, _ := supported.ListValues()
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if text.CompareFold(row.WireName(), []byte("Require")) != 0 {
			continue
		}
		unknown := false
		valid := walkRequiredOptions(row.Value(), func(tag []byte) bool {
			unknown = !hasEndpointCapabilityValue(items, tag, true)
			return !unknown
		})
		if unknown {
			return ErrUnsupportedRequestExtension
		}
		if !valid {
			return ErrInvalidReplacementRequest
		}
		if bytes.Count(row.Value(), []byte(",")) >= replacementOptionsPerRow {
			if err := writeReplacementRequirements(message, i, row.Value()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Endpoint) replacesWrongEarlyRecipient(replaces sip.ReplacesValue) bool {
	// The supplied tags are oriented to the receiver. Reverse them to
	// recognize an original dialog known to the sending endpoint.
	replaces.ToTag, replaces.FromTag = replaces.FromTag, replaces.ToTag
	e.mu.Lock()
	defer e.mu.Unlock()
	original := e.dialogs.ReplacesMatch(replaces, retainedReplacementDialog)
	return original != nil && original.activity.FromInvite() &&
		original.Info.State == DialogEarly && original.Info.Role == TransactionClient
}

func validateReplacementInviteEnvelope(message *sip.Message) error {
	key, _, _, err := dialog.InviteIdentity(message)
	if err != nil {
		return err
	}
	if key.RemoteTag != "" {
		return ErrInvalidDialog
	}
	if err := checkDialogInviteContact(message); err != nil {
		return err
	}
	if _, err := transaction.Singleton(message, "Max-Forwards", "", sip.HeaderMaxForwards); err != nil {
		return err
	}
	via, err := transaction.TopVia(message)
	if err != nil {
		return err
	}
	if via == nil {
		return ErrInvalidTransaction
	}
	_, _, err = transaction.DeriveKey(via, TransactionServer, message.Method())
	return err
}

func validateURIReplacementWire(out *SendContext, wire []byte) error {
	if out.shared.uriReplacement {
		if err := checkDialogInviteWireContact(wire); err != nil {
			return &logging.OwnedError{Primary: ErrInvalidReplacementRequest, Secondary: err}
		}
	}
	return nil
}
