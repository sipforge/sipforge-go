package transaction

// AwaitingClientResponse reports whether a client transaction is in either
// of the phases where it is waiting for a final response.
func (p Phase) AwaitingClientResponse() bool {
	return p.State == Calling || p.State == Proceeding
}

// InviteReply identifies how an INVITE client can use a received response.
type InviteReply uint8

const (
	InviteReplyIgnore         InviteReply = iota // The phase does not use this response.
	InviteReplyProvisional                       // Observe a provisional response.
	InviteReplySuccess                           // Accept a successful final response.
	InviteReplyFailure                           // Complete with a failure and send its ACK.
	InviteReplySuccessReplay                     // Observe a successful response during retention.
	InviteReplyFailureReplay                     // Retransmit the failure ACK during retention.
	InviteReplyRetainedIgnore                    // Check retention expiry before ignoring the response.
)

// ClassifyInviteReply classifies a received status without advancing the
// transaction. Owners check retention deadlines and reclassify after
// callbacks or other work that may change the phase.
func ClassifyInviteReply(state State, status int) InviteReply {
	switch state {
	case Calling, Proceeding:
		switch {
		case status >= 100 && status < 200:
			return InviteReplyProvisional
		case status >= 200 && status < 300:
			return InviteReplySuccess
		case status >= 300 && status < 700:
			return InviteReplyFailure
		}
	case Accepted:
		if status >= 200 && status < 300 {
			return InviteReplySuccessReplay
		}
		return InviteReplyRetainedIgnore
	case Completed:
		if status >= 300 && status < 700 {
			return InviteReplyFailureReplay
		}
		return InviteReplyRetainedIgnore
	}
	return InviteReplyIgnore
}

// Match reports whether the owner should match the response to the request
// and confirm an original write that is still pending.
func (reply InviteReply) Match() bool {
	switch reply {
	case InviteReplyProvisional, InviteReplySuccess, InviteReplyFailure,
		InviteReplySuccessReplay, InviteReplyFailureReplay:
		return true
	default:
		return false
	}
}

// Retained reports whether the owner must check retention expiry before
// handling the response, even if its status will be ignored.
func (reply InviteReply) Retained() bool {
	switch reply {
	case InviteReplySuccessReplay, InviteReplyFailureReplay, InviteReplyRetainedIgnore:
		return true
	default:
		return false
	}
}
