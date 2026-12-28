package transaction

import (
	"fmt"
	"math"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
)

// RetryableMethod reports whether a method can start a new authenticated transaction.
func RetryableMethod(method sip.Method) bool {
	switch method.Kind() {
	case sip.MethodInvalid, sip.MethodAck, sip.MethodCancel:
		return false
	default:
		return true
	}
}

// NextRetryCSeq increments a request CSeq, preserving the method and wire name.
func NextRetryCSeq(message *sip.Message) (sip.Header, error) {
	current, err := Singleton(message, "CSeq", "", sip.HeaderCSeq)
	if err != nil {
		return sip.Header{}, err
	}
	number, method, ok := current.CSeq()
	if !ok || !RetryableMethod(method) || !method.Equal(message.Method()) {
		return sip.Header{}, fmt.Errorf("%w: invalid Digest request CSeq method", ErrInvalid)
	}
	if number >= math.MaxInt32 {
		return sip.Header{}, fmt.Errorf("%w: SIP request CSeq is exhausted", ErrInvalid)
	}
	value := strconv.AppendUint(nil, uint64(number)+1, 10)
	value = append(value, ' ')
	value = append(value, method.Token()...)
	return requestfields.Parse(current.WireName(), value)
}

// CallID returns the unique Call-ID in the transaction envelope.
func CallID(message *sip.Message) (string, error) {
	header, err := Singleton(message, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return "", err
	}
	value, _ := header.CallID()
	return string(value), nil
}
