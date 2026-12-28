// Package dialog owns SIP dialog branches, sequence and route state, usages and replacement.
package dialog

import (
	"errors"
	"slices"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ErrInvalid indicates an invalid or conflicting dialog identity.
var ErrInvalid = errors.New("invalid SIP dialog")

// ErrState indicates that a dialog cannot perform the operation in its current state.
var ErrState = errors.New("invalid SIP dialog state")

// ErrInvalidURI indicates a missing or invalid ordinary SIP or SIPS dialog URI.
var ErrInvalidURI = errors.New("invalid SIP dialog URI")

// Key identifies a branch using exact, case-sensitive strings.
type Key struct {
	CallID, LocalTag, RemoteTag string
}

// Complete reports whether all fields required for dialog lookup are present.
func (key Key) Complete() bool {
	return key.CallID != "" && key.LocalTag != "" && key.RemoteTag != ""
}

// State describes the establishment of a dialog branch.
type State uint8

const (
	Initial    State = iota + 1 // Awaiting establishment of a dialog branch.
	Early                       // Established before a successful final response.
	Confirmed                   // Established by a successful final response or accepted NOTIFY.
	Terminated                  // Retired from lookup, with snapshots still readable.
)

// Info describes one dialog branch. Role identifies the initial dialog-forming
// request's role. Local and Remote preserve the corresponding address fields
// from that role's perspective. Routes contains the ordered route set for
// subsequent requests.
type Info struct {
	Key                       Key
	Role                      transaction.Role
	State                     State
	Local, Remote, Contact    sip.Header
	Target                    *sip.URI
	Routes                    []sip.Header
	NextLocalCSeq, RemoteCSeq uint32
	HasRemoteCSeq             bool
}

// Clone returns a snapshot with independent header, URI and route storage.
func (info Info) Clone() Info {
	info.Local = info.Local.Clone()
	info.Remote = info.Remote.Clone()
	info.Contact = info.Contact.Clone()
	info.Target = info.Target.Clone()
	info.Routes = slices.Clone(info.Routes)
	for i, row := range info.Routes {
		info.Routes[i] = row.Clone()
	}
	return info
}

// ValidateIdentity checks whether the key and role meet the requirements
// of the branch's establishment state.
func (info Info) ValidateIdentity() error {
	if info.Key.CallID == "" || info.Key.LocalTag == "" ||
		(info.Role != transaction.ClientRole && info.Role != transaction.ServerRole) {
		return ErrInvalid
	}
	switch info.State {
	case Initial:
		if info.Role == transaction.ServerRole && !info.Key.Complete() {
			return ErrInvalid
		}
	case Early, Confirmed:
		if !info.Key.Complete() {
			return ErrInvalid
		}
	default:
		return ErrState
	}
	return nil
}

// KeyFromMessage derives an owned key with To as the local party and From as
// the remote party. Set allowUntaggedTo to accept an incomplete key before
// the local tag has been established.
func KeyFromMessage(message *sip.Message, allowUntaggedTo bool) (Key, error) {
	id, err := transaction.Singleton(message, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return Key{}, errors.Join(ErrInvalid, err)
	}
	local, err := transaction.Singleton(message, "To", "t", sip.HeaderTo)
	if err != nil {
		return Key{}, errors.Join(ErrInvalid, err)
	}
	remote, err := transaction.Singleton(message, "From", "f", sip.HeaderFrom)
	if err != nil {
		return Key{}, errors.Join(ErrInvalid, err)
	}
	callID, _ := id.CallID()
	localAddress, _ := local.Address()
	remoteAddress, _ := remote.Address()
	if err := requestfields.ValidateParameters(localAddress.Parameters()); err != nil {
		return Key{}, errors.Join(ErrInvalid, err)
	}
	if err := requestfields.ValidateParameters(remoteAddress.Parameters()); err != nil {
		return Key{}, errors.Join(ErrInvalid, err)
	}
	localTag, _ := localAddress.Tag()
	remoteTag, _ := remoteAddress.Tag()
	if len(callID) == 0 || (!allowUntaggedTo && len(localTag) == 0) || len(remoteTag) == 0 {
		return Key{}, ErrInvalid
	}
	return Key{CallID: string(callID), LocalTag: string(localTag), RemoteTag: string(remoteTag)}, nil
}
