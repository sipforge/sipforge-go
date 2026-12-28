package endpoint

import (
	"errors"
	"math"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/internal/requestline"
	"github.com/sipforge/sipforge-go/sip"
)

var (
	// ErrInvalidRequestTarget classifies a missing, ambiguous or invalid Request-URI.
	ErrInvalidRequestTarget = requestline.ErrTarget
	// ErrInvalidRequestHeader classifies a missing, ambiguous or invalid input header.
	ErrInvalidRequestHeader = requestfields.ErrInvalidHeader
)

// RequestSpec supplies values for an unsent SIP request. Select either the
// typed representation or the text representation for each field. A nonnil
// text slice supplies that field, even when empty. Target, From and To are
// required. An omitted Call-ID is generated and an omitted Contact stays absent.
// Keep all input storage stable until NewRequest returns.
type RequestSpec struct {
	Method     sip.Method
	Target     *sip.URI
	TargetText []byte

	From, To, CallID, Contact                 sip.Header
	FromText, ToText, CallIDText, ContactText []byte

	CSeq    uint32
	HasCSeq bool // Otherwise the endpoint assigns a sequence number.

	TextBody []byte // A nonnil slice supplies a counted text/plain body.
}

// NewRequest prepares an unsent request with independent storage. The caller
// owns one reference to the resulting send context and must release it if the
// request stays unsent. The Via is a placeholder for the sending transport.
func (e *Endpoint) NewRequest(spec RequestSpec) (*SendContext, error) {
	const op = "prepare request"
	if err := e.prepareMessage(); err != nil {
		return nil, endpointError(op, "", err)
	}
	msg, err := prepareRequestLine(spec.Method, spec.Target, spec.TargetText)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	if err := e.prepareRequestHeaders(msg, spec); err != nil {
		return nil, endpointError(op, "", err)
	}
	uriReplacement, err := projectReplacementURI(msg)
	if err != nil {
		e.logUntracedDiagnosticError(LogDebug, "transfer", "prepare", "SIP replacement URI rejected", err)
		return nil, endpointError(op, "", err)
	}
	if spec.TextBody != nil {
		body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, spec.TextBody)
		if err != nil {
			return nil, endpointError(op, "", err)
		}
		if err := msg.SetBody(body); err != nil {
			return nil, endpointError(op, "", err)
		}
	}
	out := newSendContext(e, msg)
	out.shared.uriReplacement = uriReplacement
	return out, nil
}

func prepareRequestLine(method sip.Method, target *sip.URI, text []byte) (*sip.Message, error) {
	return requestline.New(method, target, text)
}

func (e *Endpoint) prepareRequestHeaders(msg *sip.Message, spec RequestSpec) error {
	from, err := requestInputHeader("From", sip.HeaderFrom, spec.From, spec.FromText, true, sip.SIPURIProtocolFromTo)
	if err != nil {
		return err
	}
	to, err := requestInputHeader("To", sip.HeaderTo, spec.To, spec.ToText, true, sip.SIPURIProtocolFromTo)
	if err != nil {
		return err
	}
	callID, err := requestInputHeader("Call-ID", sip.HeaderCallID, spec.CallID, spec.CallIDText, false, sip.SIPURIUtility)
	if err != nil {
		return err
	}
	contactField := sip.SIPURIProtocolDialogContact
	if msg.Method().Kind() == sip.MethodRegister {
		contactField = sip.SIPURIProtocolRegistrationContact
	}
	contact, err := requestInputHeader("Contact", sip.HeaderContact, spec.Contact, spec.ContactText, false, contactField)
	if err != nil {
		return err
	}
	address, ok := from.Address()
	if !ok {
		return requestHeaderError("From", errors.New("missing typed SIP address"))
	}
	if _, present := address.Tag(); !present {
		from, err = appendAddressTag(from, newRequestIdentifier())
		if err != nil {
			return requestHeaderError("From", err)
		}
	}
	if callID.Type() == sip.HeaderInvalid {
		callID, err = parseCountedHeaderValue([]byte("Call-ID"), newRequestIdentifier())
		if err != nil {
			return requestHeaderError("Call-ID", err)
		}
	}
	via, err := sip.BorrowGenericHeader([]byte("Via"), nil)
	if err != nil {
		return err
	}
	maxForwards, err := parseCountedHeaderValue([]byte("Max-Forwards"), []byte("70"))
	if err != nil {
		return err
	}
	cseq, err := e.requestCSeq(spec.CSeq, spec.HasCSeq, msg.Method())
	if err != nil {
		return err
	}
	for _, header := range [...]sip.Header{via, maxForwards, from, to, callID, cseq, contact} {
		if header.Type() != sip.HeaderInvalid {
			if err := msg.AppendHeader(header); err != nil {
				return err
			}
		}
	}
	return nil
}

func requestInputHeader(name string, kind sip.HeaderType, header sip.Header, text []byte, required bool, uriField sip.SIPURIProtocolField) (sip.Header, error) {
	return requestfields.InputHeader(name, kind, header, text, required, uriField)
}

func validateRequestAddress(header sip.Header, uriField sip.SIPURIProtocolField) error {
	return requestfields.ValidateAddress(header, uriField)
}

func validateRequestFieldParameters(parameters []sip.HeaderParameter) error {
	return requestfields.ValidateParameters(parameters)
}

func requestHeaderError(name string, cause error) error {
	return requestfields.HeaderError(name, cause)
}

func parseCountedHeaderValue(name, value []byte) (sip.Header, error) {
	return requestfields.Parse(name, value)
}

func appendAddressTag(header sip.Header, tag []byte) (sip.Header, error) {
	return requestfields.AppendAddressTag(header, tag)
}

func newRequestIdentifier() []byte {
	return requestfields.NewIdentifier()
}

func (e *Endpoint) requestCSeq(sequence uint32, explicit bool, method sip.Method) (sip.Header, error) {
	if explicit {
		if sequence > math.MaxInt32 {
			return sip.Header{}, errors.New("SIP request CSeq is out of range")
		}
	} else {
		for {
			previous := e.requestSequence.Load()
			if previous >= math.MaxInt32 {
				return sip.Header{}, errors.New("SIP request CSeq is exhausted")
			}
			sequence = previous + 1
			if e.requestSequence.CompareAndSwap(previous, sequence) {
				break
			}
		}
	}
	value := strconv.AppendUint(nil, uint64(sequence), 10)
	value = append(value, ' ')
	value = append(value, method.Token()...)
	return parseCountedHeaderValue([]byte("CSeq"), value)
}
