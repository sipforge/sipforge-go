package transaction

import (
	"fmt"
	"math"
	"strings"

	"github.com/sipforge/sipforge-go/sip"
)

// Identity owns the transaction's wire key, method and original branch.
// Bytes is its admission charge. Endpoint composition may include additional
// request identity storage in that charge.
type Identity struct {
	Key    Key
	Branch string
	Method sip.Method
	CSeq   uint32
	Merge  MergeKey
	Bytes  int
}

// ClientIdentity derives an owned client identity. newBranch supplies the complete
// branch only when the request lacks one. A nil source requires an existing branch.
func ClientIdentity(m *sip.Message, invite bool, newBranch func() string) (id Identity, needsBranch bool, err error) {
	if !m.IsRequest() {
		return id, false, fmt.Errorf("%w: client creation requires a SIP request", ErrInvalid)
	}
	cseq, method, err := CSeq(m, invite)
	if err != nil {
		return id, false, err
	}
	via, err := TopVia(m)
	if err != nil {
		return id, false, err
	}
	branch, supplied := via.Branch()
	spelling := string(branch)
	if !supplied {
		if newBranch == nil {
			return id, false, fmt.Errorf("%w: client transaction requires a Via branch", ErrInvalid)
		}
		spelling = newBranch()
	}
	key := NewClientKey(spelling, method)
	id, err = NewIdentity(key, spelling, method, cseq, MergeKey{})
	return id, !supplied && err == nil, err
}

// ServerIdentity derives an owned server identity from a request.
func ServerIdentity(m *sip.Message, invite bool) (Identity, error) {
	if !m.IsRequest() {
		return Identity{}, fmt.Errorf("%w: server creation requires a SIP request", ErrInvalid)
	}
	cseq, method, err := CSeq(m, invite)
	if err != nil {
		return Identity{}, err
	}
	via, err := TopVia(m)
	if err != nil {
		return Identity{}, err
	}
	key, branch, err := DeriveKey(via, ServerRole, method)
	if err != nil {
		return Identity{}, err
	}
	merge, err := mergeIdentity(m, key.Method(), cseq)
	if err != nil {
		return Identity{}, err
	}
	return NewIdentity(key, branch, method, cseq, merge)
}

// NewIdentity owns the method and computes the stored identity size in bytes.
func NewIdentity(key Key, branch string, method sip.Method, cseq uint32, merge MergeKey) (Identity, error) {
	// An already lowercase branch shares its backing with the key. The
	// merge key shares the key's method string. The Method snapshot owns
	// its token separately.
	size := len(key.Method())
	var separateBranch string
	if branch != key.Branch() {
		separateBranch = branch
	}
	for _, text := range []string{key.Branch(), separateBranch, key.Method(), key.SentByHost(), merge.FromTag, merge.CallID} {
		if len(text) > math.MaxInt-size {
			return Identity{}, fmt.Errorf("%w: transaction identity text exceeds supported size", ErrInvalid)
		}
		size += len(text)
	}
	return Identity{Key: key, Branch: branch, Method: method.Clone(), CSeq: cseq, Merge: merge, Bytes: size}, nil
}

// MergedRequestIdentity derives the lookup identity of an untagged request.
func MergedRequestIdentity(m *sip.Message) (MergeKey, bool, error) {
	if !m.IsRequest() {
		return MergeKey{}, false, fmt.Errorf("%w: merge query requires a SIP request", ErrInvalid)
	}
	to, err := Singleton(m, "To", "t", sip.HeaderTo)
	if err != nil {
		return MergeKey{}, false, err
	}
	address, _ := to.Address()
	if _, tagged := address.Tag(); tagged {
		return MergeKey{}, false, nil
	}
	cseq, method, err := CSeq(m, true)
	if err != nil {
		return MergeKey{}, false, err
	}
	key, err := mergeIdentity(m, string(method.Token()), cseq)
	return key, key.FromTag != "" && err == nil, err
}

func mergeIdentity(m *sip.Message, method string, cseq uint32) (MergeKey, error) {
	from, err := Singleton(m, "From", "f", sip.HeaderFrom)
	if err != nil {
		return MergeKey{}, err
	}
	callID, err := Singleton(m, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return MergeKey{}, err
	}
	address, _ := from.Address()
	tag, present := address.Tag()
	if !present {
		return MergeKey{}, nil
	}
	value, _ := callID.CallID()
	return MergeKey{FromTag: strings.ToLower(string(tag)), CallID: string(value), Method: method, CSeq: cseq}, nil
}
