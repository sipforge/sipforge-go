package invite

import (
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func receivedInviteProgress(event sipforge.TransactionEvent) bool {
	return event.Kind == sipforge.TransactionReceive && event.State == sipforge.TransactionProceeding &&
		event.Receive != nil && event.Err == nil && event.StatusCode > 100 && event.StatusCode < 200
}

func writeTrickleRetryFields(message *sip.Message, wire trickleWire) error {
	if err := writeRecvInfo(message, wire.recv); err != nil {
		return err
	}
	if err := setTrickleOption(message, sip.HeaderSupported, wire.supported); err != nil {
		return err
	}
	return setTrickleOption(message, sip.HeaderRequire, wire.required)
}
