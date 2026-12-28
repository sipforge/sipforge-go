package forwarding

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/netip"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
	"github.com/sipforge/sipforge-go/transport"
)

// PrepareResponse copies a SIP response and removes its first Via value.
// The result is editable and independent of message. The next Via is an
// independent read-only snapshot. A nil Via selects local handling.
func PrepareResponse(message *sip.Message) (*sip.Message, *sip.ViaHeader, error) {
	if message.StatusCode() == 0 {
		return nil, nil, transaction.ErrInvalid
	}
	out, err := message.Clone()
	if err != nil {
		return nil, nil, err
	}
	if _, found, err := out.RemoveTopVia(); err != nil {
		return nil, nil, err
	} else if !found {
		return nil, nil, fmt.Errorf("%w: forwarded response requires a top Via", routing.ErrInvalidRoute)
	}
	_, header, found := out.FindHeaderByName([]byte("Via"), []byte("v"), 0)
	if !found {
		return out, nil, nil
	}
	// A constructed message can hold a grouped generic Via with its original
	// spelling. Reuse the transaction parser for its first logical value.
	next, typed := header.Clone().Via()
	if !typed {
		next, err = transaction.TopVia(out)
		if err != nil {
			return nil, nil, err
		}
		if next == nil {
			return nil, nil, fmt.Errorf("%w: forwarded response has an empty next Via", routing.ErrInvalidRoute)
		}
	}
	return out, next, nil
}

// WireIdentity identifies the correlation fields of either forwarding leg.
// Via received and rport annotations do not affect the identity. The
// upstream server transaction still owns its original response route.
func WireIdentity(message *sip.Message) ([sha256.Size]byte, error) {
	var identity [sha256.Size]byte
	via, err := transaction.TopVia(message)
	if err != nil {
		return identity, err
	}
	branch, present := via.Branch()
	host, protocol := via.SentByHost(), via.Transport()
	if !present || len(host) == 0 || len(protocol) == 0 {
		return identity, transaction.ErrInvalid
	}
	number, method, err := transaction.CSeq(message, true)
	if err != nil {
		return identity, err
	}
	header, err := transaction.Singleton(message, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return identity, err
	}
	callID, _ := header.CallID()
	if ip, err := netip.ParseAddr(string(host)); err == nil {
		host = ip.Unmap().AppendTo(nil)
	}
	port, explicit := via.SentByPort()
	if !explicit {
		port = transport.UDP.Info().DefaultPort
		if bytes.EqualFold(protocol, []byte("TLS")) {
			port = transport.TLS.Info().DefaultPort
		}
	}
	hash := sha256.New()
	for _, part := range [][]byte{bytes.ToLower(protocol), bytes.ToLower(host), branch, callID, method.Token()} {
		writeCounted(hash, part)
	}
	var numeric [6]byte
	binary.BigEndian.PutUint16(numeric[:2], port)
	binary.BigEndian.PutUint32(numeric[2:], number)
	_, _ = hash.Write(numeric[:])
	hash.Sum(identity[:0])
	return identity, nil
}

// CaptureResponse reads the downstream response identity from finalized
// request bytes. It verifies the first Via branch and the identity after
// removing that Via. The result can be compared with an incoming response
// through WireIdentity.
func CaptureResponse(wire []byte, branch string, upstream [sha256.Size]byte) ([sha256.Size]byte, error) {
	// Correlation uses standard fields and no ingress hooks or custom parsers.
	message, err := sip.Parse(wire)
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("%w: forwarded request wire: %w", transaction.ErrInvalid, err)
	}
	identity, err := WireIdentity(message)
	if err != nil {
		return identity, err
	}
	first, found, err := message.RemoveTopVia()
	if err != nil {
		return identity, err
	}
	if !found {
		return identity, transaction.ErrInvalid
	}
	via, _ := first.Via()
	actual, _ := via.Branch()
	if string(actual) != branch {
		return identity, transaction.ErrInvalid
	}
	if next, err := WireIdentity(message); err != nil || next != upstream {
		return identity, transaction.ErrInvalid
	}
	return identity, nil
}
