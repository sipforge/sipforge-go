package transaction

import (
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

// ServerResponseCallID validates a response's status, method, CSeq and
// transaction key against id. It returns an independently owned Call-ID
// for comparison with the original request's Call-ID.
func (id Identity) ServerResponseCallID(message *sip.Message) (string, error) {
	status := message.StatusCode()
	kind := id.Method.Kind()
	invite := kind == sip.MethodInvite
	methodToken := id.Key.Method()
	if id.Key.Role() != ServerRole || status < 100 || status > 699 ||
		(kind == sip.MethodCancel && (status == 401 || status == 407)) ||
		(status == 202 && (methodToken == "SUBSCRIBE" || methodToken == "NOTIFY")) ||
		(!invite && status != 100 && (status < 200 || status == 408)) {
		return "", ErrInvalid
	}
	sequence, method, err := CSeq(message, invite)
	if err != nil {
		return "", err
	}
	if sequence != id.CSeq || !method.Equal(id.Method) {
		return "", ErrInvalid
	}
	via, err := TopVia(message)
	if err != nil {
		return "", err
	}
	key, _, err := DeriveKey(via, ServerRole, method)
	if err != nil {
		return "", err
	}
	if key != id.Key {
		return "", ErrInvalid
	}
	callID, err := Singleton(message, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return "", err
	}
	value, _ := callID.CallID()
	return string(value), nil
}

// CanSendInviteResponse reports whether the phase allows a validated response.
// Accepted admits only success responses strictly before Timer L expires.
func CanSendInviteResponse(state State, status int, now, acceptedUntil time.Time) bool {
	switch state {
	case Trying, Proceeding:
		return true
	case Accepted:
		return status >= 200 && status < 300 && now.Before(acceptedUntil)
	default:
		return false
	}
}

// InviteResponseQueue snapshots the active attempt and the waiting slot at
// INVITE response admission. The owner serializes capture with sends and CANCEL.
type InviteResponseQueue struct {
	Active         bool // A response attempt currently holds the send slot.
	Automatic      bool // The active attempt is automatic Trying.
	Published      bool // The active response outcome has been published.
	Waiting        bool // A later response already occupies the waiting slot.
	CancelReserved bool // CANCEL has reserved a final response.
	ActiveStatus   int  // Status code of the active response attempt.
}

// CanQueueInviteResponse reports whether another validated INVITE response can
// be admitted. A send can wait behind an automatic attempt, a published
// provisional or an active success in Accepted.
func CanQueueInviteResponse(state State, queue InviteResponseQueue) bool {
	if queue.Waiting || queue.CancelReserved {
		return false
	}
	publishedProvisional := queue.Published && queue.ActiveStatus > 100 && queue.ActiveStatus < 200
	activeSuccess := state == Accepted && queue.ActiveStatus >= 200 && queue.ActiveStatus < 300
	return !queue.Active || queue.Automatic || publishedProvisional || activeSuccess
}

// CanSendNonInviteResponse reports whether the phase allows a new ordinary
// server response. The transaction owner checks availability and send ownership.
func CanSendNonInviteResponse(state State) bool {
	return state == Trying || state == Proceeding
}

// ReplayNonInviteDuplicate decides whether to replay a saved response for a
// duplicate request. A reliable pending write delays replay until settlement.
func ReplayNonInviteDuplicate(state State, hasReplay, unreliable, responsePending bool) (send, wait bool) {
	if !hasReplay || (state != Proceeding && state != Completed) {
		return false, false
	}
	if !unreliable && responsePending {
		return false, true
	}
	return true, false
}
