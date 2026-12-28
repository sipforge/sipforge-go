package dialog

import (
	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// InviteIdentity derives the Call-ID, client-oriented dialog tags and
// numeric CSeq of an INVITE request or response. The returned To row is
// borrowed from the message and the remote tag may be empty.
func InviteIdentity(message *sip.Message) (Key, sip.Header, uint32, error) {
	var key Key
	callID, err := transaction.Singleton(message, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return key, sip.Header{}, 0, err
	}
	from, err := transaction.Singleton(message, "From", "f", sip.HeaderFrom)
	if err != nil {
		return key, sip.Header{}, 0, err
	}
	to, err := transaction.Singleton(message, "To", "t", sip.HeaderTo)
	if err != nil {
		return key, sip.Header{}, 0, err
	}
	sequence, method, err := transaction.CSeq(message, true)
	if err != nil {
		return key, sip.Header{}, 0, err
	}
	id, _ := callID.CallID()
	fromAddress, _ := from.Address()
	toAddress, _ := to.Address()
	if err := requestfields.ValidateParameters(fromAddress.Parameters()); err != nil {
		return key, sip.Header{}, 0, err
	}
	if err := requestfields.ValidateParameters(toAddress.Parameters()); err != nil {
		return key, sip.Header{}, 0, err
	}
	localTag, _ := fromAddress.Tag()
	remoteTag, _ := toAddress.Tag()
	if len(id) == 0 || len(localTag) == 0 || method.Kind() != sip.MethodInvite {
		return key, sip.Header{}, 0, ErrInvalid
	}
	return Key{CallID: string(id), LocalTag: string(localTag), RemoteTag: string(remoteTag)}, to, sequence, nil
}

// InviteBranchResponse describes the branch state, remote party, target and
// routes learned from a tagged 101–299 response. Use a projection once,
// either to update an existing branch or to create a fork.
type InviteBranchResponse struct {
	key    Key
	remote sip.Header
	target *sip.URI
	routes []sip.Header
	state  State
}

// ProjectInviteBranchResponse validates the remote address and projects the
// Contact and Record-Route of a matched response. Supply key and to from
// InviteIdentity for the same message. Keep the borrowed To storage live
// until Update or Fork returns.
func ProjectInviteBranchResponse(message *sip.Message, key Key, to sip.Header) (InviteBranchResponse, error) {
	status := message.StatusCode()
	if status <= 100 || status >= 300 || !key.Complete() {
		return InviteBranchResponse{}, ErrInvalid
	}
	if _, err := AddressURI(to); err != nil {
		return InviteBranchResponse{}, err
	}
	target, routes, err := ClientRouteSet(message)
	if err != nil {
		return InviteBranchResponse{}, err
	}
	state := Early
	if status >= 200 {
		state = Confirmed
	}
	return InviteBranchResponse{key: key, remote: to, target: target, routes: routes, state: state}, nil
}

// Update projects a matched response onto the current branch after the owner
// has selected that branch for establishment or confirmation. An early
// branch's refreshed target takes precedence over the final response's
// target. The current branch's sequence history survives.
// The result reuses unchanged current fields and adopts the projected routes
// and target.
func (response InviteBranchResponse) Update(current Info, refreshedTarget bool) Info {
	if current.Key.RemoteTag == "" {
		current.Remote = response.remote.Clone()
	}
	if current.State != Early || !refreshedTarget {
		current.Target = response.target
	}
	current.Key, current.Routes, current.State = response.key, response.routes, response.state
	return current
}

// Fork projects a distinct remote branch of the original INVITE. The fork
// starts its own CSeq history from initialCSeq, even if the original branch
// has advanced. The result shares immutable local fields with the original
// branch and adopts the projected routes and target.
func (response InviteBranchResponse) Fork(original Info, initialCSeq uint32) Info {
	original.Key, original.State = response.key, response.state
	original.Remote, original.Target, original.Routes = response.remote.Clone(), response.target, response.routes
	original.NextLocalCSeq = initialCSeq + 1
	original.RemoteCSeq, original.HasRemoteCSeq = 0, false
	return original
}
