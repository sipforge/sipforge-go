package dialog

import (
	"bytes"
	"errors"
	"io"

	"github.com/sipforge/sipforge-go/sip"
)

// ErrCapacity identifies a dialog storage or branch limit.
var ErrCapacity = errors.New("SIP dialog capacity exceeded")

func countBytes(info Info, extra, limit int) (int, error) {
	if extra < 0 || extra > limit {
		return 0, ErrCapacity
	}
	size := extra
	add := func(n int) bool {
		if n > limit-size {
			return false
		}
		size += n
		return true
	}
	for _, value := range [...]string{info.Key.CallID, info.Key.LocalTag, info.Key.RemoteTag} {
		if !add(len(value)) {
			return 0, ErrCapacity
		}
	}
	addHeader := func(header sip.Header) bool {
		return add(len(header.WireName())) && add(len(header.Value()))
	}
	for _, row := range [...]sip.Header{info.Local, info.Remote, info.Contact} {
		if !addHeader(row) {
			return 0, ErrCapacity
		}
	}
	for _, row := range info.Routes {
		if !addHeader(row) {
			return 0, ErrCapacity
		}
	}
	target, err := CountTargetBytes(info.Target, limit-size)
	if err != nil {
		return 0, err
	}
	return size + target, nil
}

// CountTargetBytes measures the storage retained by a usable SIP or SIPS
// dialog target. It returns ErrCapacity when the charge exceeds limit.
func CountTargetBytes(target *sip.URI, limit int) (int, error) {
	u, ok := target.AsSIPURI()
	if !ok {
		return 0, ErrInvalidURI
	}
	if limit <= 0 {
		return 0, ErrCapacity
	}
	// Utility rendering includes method and URI headers. Grow scratch only
	// within the remaining charge and keep ordinary URI measurements on stack.
	var scratch [256]byte
	wire := scratch[:min(len(scratch), limit)]
	for {
		n, err := u.WriteToBuffer(wire, sip.SIPURIWriteOptions{})
		if err == nil {
			// Check the Request-URI profile before retaining a usable remote
			// target. A nil buffer validates without copying the target.
			_, err := u.WriteToBuffer(nil, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest})
			if !errors.Is(err, io.ErrShortBuffer) {
				return 0, errors.Join(ErrInvalidURI, err)
			}
			return retainedTargetBytes(u, wire[:n], limit)
		}
		if !errors.Is(err, io.ErrShortBuffer) {
			return 0, errors.Join(ErrInvalidURI, err)
		}
		if len(wire) == limit {
			return 0, ErrCapacity
		}
		wire = make([]byte, len(wire)+min(len(wire), limit-len(wire)))
	}
}

func retainedTargetBytes(uri *sip.SIPURI, wire []byte, limit int) (int, error) {
	size := len(wire)
	// Escaped components can retain both the raw and decoded spellings.
	if bytes.IndexByte(wire, '%') >= 0 {
		if size > limit-size {
			return 0, ErrCapacity
		}
		size *= 2
	}
	// Recognized names can render canonically while retaining escapes. The
	// Request-URI validation above has already checked their uniqueness.
	var extra int
	for _, name := range [...]string{"user", "transport", "maddr", "ttl", "lr", "method"} {
		if _, present := uri.Parameter(name); present {
			extra += 3 * len(name)
		}
	}
	if _, present := uri.TTL(); present {
		// Three escaped digits plus their decoded bytes can render as one.
		extra += 11
	}
	if extra > limit-size {
		return 0, ErrCapacity
	}
	return size + extra, nil
}
