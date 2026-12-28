package auth

import (
	"crypto/fips140"
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"io"

	"github.com/sipforge/sipforge-go/internal/text"
)

// DigestAlgorithm identifies a SIP Digest algorithm. The zero value
// identifies no algorithm.
type DigestAlgorithm uint8

const (
	// DigestMD5 identifies the legacy MD5 algorithm.
	DigestMD5 DigestAlgorithm = iota + 1
	// DigestSHA256 identifies SHA-256.
	DigestSHA256
	// DigestSHA512256 identifies the SHA-512/256 variant.
	DigestSHA512256
	// DigestAKAv1MD5 identifies the AKAv1-MD5 mobile authentication profile.
	DigestAKAv1MD5
	// DigestAKAv2MD5 identifies the AKAv2-MD5 mobile authentication profile.
	DigestAKAv2MD5
)

// DigestAlgorithmInfo describes a known SIP Digest algorithm independently
// of the policy that permits its use.
type DigestAlgorithmInfo struct {
	Algorithm DigestAlgorithm
	Token     string // Canonical SIP algorithm token.
	Size      int    // Digest length in bytes.
	HexSize   int    // Digest length in hexadecimal characters.
}

// Info returns metadata for a known algorithm, including a disabled one.
func (algorithm DigestAlgorithm) Info() (DigestAlgorithmInfo, bool) {
	var token string
	var size int
	switch algorithm {
	case DigestMD5:
		token, size = "MD5", md5.Size
	case DigestSHA256:
		token, size = "SHA-256", sha256.Size
	case DigestSHA512256:
		token, size = "SHA-512-256", sha512.Size256
	case DigestAKAv1MD5:
		token, size = "AKAv1-MD5", md5.Size
	case DigestAKAv2MD5:
		token, size = "AKAv2-MD5", md5.Size
	default:
		return DigestAlgorithmInfo{}, false
	}
	return DigestAlgorithmInfo{Algorithm: algorithm, Token: token, Size: size, HexSize: hex.EncodedLen(size)}, true
}

func (algorithm DigestAlgorithm) isAKA() bool {
	return algorithm == DigestAKAv1MD5 || algorithm == DigestAKAv2MD5
}

// DigestPolicy controls the applicable SIP Digest algorithms and the legacy
// calculation independently of the endpoint's transport configuration. The
// zero policy enables the modern SHA-256 and SHA-512-256 algorithms.
type DigestPolicy struct {
	// AllowMD5 enables MD5 compatibility outside native Go FIPS mode.
	AllowMD5 bool
	// LegacyNoQOP enables the no-qop calculation for eligible challenges
	// when AllowMD5 permits MD5.
	LegacyNoQOP bool
}

// Supports reports whether policy and the running Go process allow algorithm.
func (policy DigestPolicy) Supports(algorithm DigestAlgorithm) bool {
	switch algorithm {
	case DigestSHA256, DigestSHA512256:
		return true
	case DigestMD5:
		return policy.AllowMD5 && !fips140.Enabled()
	default:
		return false
	}
}

// Lookup resolves an enabled algorithm token using ASCII case folding.
func (policy DigestPolicy) Lookup(token string) (DigestAlgorithm, bool) {
	for _, algorithm := range [...]DigestAlgorithm{DigestSHA256, DigestSHA512256, DigestMD5} {
		info, _ := algorithm.Info()
		if text.CompareFold([]byte(token), []byte(info.Token)) == 0 && policy.Supports(algorithm) {
			return algorithm, true
		}
	}
	return 0, false
}

func newDigestHash(algorithm DigestAlgorithm) hash.Hash {
	switch algorithm {
	case DigestMD5:
		if !fips140.Enabled() {
			return md5.New()
		}
	case DigestSHA256:
		return sha256.New()
	case DigestSHA512256:
		return sha512.New512_256()
	}
	return nil
}

func normalizeDigestHA1(algorithm DigestAlgorithm, value string) (string, error) {
	info, ok := algorithm.Info()
	if !ok || len(value) != info.HexSize {
		return "", errors.New("invalid precomputed Digest credential length")
	}
	var decoded [sha512.Size256]byte
	n, err := hex.Decode(decoded[:], []byte(value))
	if err != nil {
		return "", errors.New("invalid precomputed Digest credential encoding")
	}
	return hex.EncodeToString(decoded[:n]), nil
}

func digestNonceCount(count uint32) string {
	var wire [4]byte
	binary.BigEndian.PutUint32(wire[:], count)
	return hex.EncodeToString(wire[:])
}

// digestProof calculates a base algorithm response for RFC 7616 auth, or
// the explicit RFC 2617 legacy MD5 profile. The caller selects the policy.
func digestProof(algorithm DigestAlgorithm, username, realm string, password []byte, ha1, method, uri, nonce, cnonce, qop string, count uint32) (string, error) {
	h := newDigestHash(algorithm)
	if h == nil {
		return "", errors.New("unavailable Digest algorithm")
	}
	if method == "" || uri == "" || nonce == "" {
		return "", errors.New("incomplete Digest request or challenge")
	}
	auth := text.CompareFold([]byte(qop), []byte("auth")) == 0
	switch {
	case auth:
		if cnonce == "" || count == 0 {
			return "", errors.New("missing Digest client nonce or nonce count")
		}
	case qop == "":
		if algorithm != DigestMD5 || cnonce != "" || count != 0 {
			return "", errors.New("invalid legacy Digest proof inputs")
		}
	default:
		return "", errors.New("unsupported Digest quality of protection")
	}

	if ha1 == "" {
		writeDigestFields(h, username, realm)
		_, _ = io.WriteString(h, ":")
		_, _ = h.Write(password)
		ha1 = digestHexSum(h)
		h.Reset()
	} else {
		var err error
		ha1, err = normalizeDigestHA1(algorithm, ha1)
		if err != nil {
			return "", err
		}
	}
	writeDigestFields(h, method, uri)
	ha2 := digestHexSum(h)
	h.Reset()
	if auth {
		writeDigestFields(h, ha1, nonce, digestNonceCount(count), cnonce, qop, ha2)
	} else {
		writeDigestFields(h, ha1, nonce, ha2)
	}
	return digestHexSum(h), nil
}

func writeDigestFields(h hash.Hash, fields ...string) {
	for i, field := range fields {
		if i != 0 {
			_, _ = io.WriteString(h, ":")
		}
		_, _ = io.WriteString(h, field)
	}
}

func digestHexSum(h hash.Hash) string {
	var sum [sha512.Size256]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}
