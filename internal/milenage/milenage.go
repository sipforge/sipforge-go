// Package milenage implements mobile-side authentication for 3GPP MILENAGE.
package milenage

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"errors"
)

// Result contains the authenticated sequence number, response and session keys.
// The caller must enforce and record sequence freshness before use.
type Result struct {
	Sequence [6]byte
	RES      [8]byte
	IK, CK   [16]byte
}

var errAuthentication = errors.New("MILENAGE network authentication failed")

// Authenticate verifies AUTN for the subscriber key and operator variant OPc.
// It returns a zero Result on failure. The caller owns sequence freshness.
func Authenticate(key, opc, rand, autn [16]byte) (Result, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return Result{}, err
	}

	// ETSI TS 135 206 §4.1. OUT2 provides both the sequence mask and RES.
	var temp, masked [16]byte
	subtle.XORBytes(temp[:], rand[:], opc[:])
	block.Encrypt(temp[:], temp[:])
	subtle.XORBytes(masked[:], temp[:], opc[:])
	out2 := deriveOutput(block, masked, opc, 0, 0x01)

	// AUTN carries masked SQN, AMF and MAC-A in that order (TS 133 102 §6.3.3).
	var sequence [6]byte
	subtle.XORBytes(sequence[:], autn[:6], out2[:6])
	var macInput [16]byte
	copy(macInput[:6], sequence[:])
	copy(macInput[6:8], autn[6:8])
	copy(macInput[8:], macInput[:8])
	subtle.XORBytes(macInput[:], macInput[:], opc[:])
	macInput = rotateLeft(macInput, 8)
	subtle.XORBytes(macInput[:], macInput[:], temp[:])
	block.Encrypt(macInput[:], macInput[:])
	subtle.XORBytes(macInput[:], macInput[:], opc[:])
	if subtle.ConstantTimeCompare(macInput[:8], autn[8:]) != 1 {
		return Result{}, errAuthentication
	}

	result := Result{
		Sequence: sequence,
		CK:       deriveOutput(block, masked, opc, 4, 0x02),
		IK:       deriveOutput(block, masked, opc, 8, 0x04),
	}
	copy(result.RES[:], out2[8:])
	return result, nil
}

func deriveOutput(block cipher.Block, input, opc [16]byte, rotation int, constant byte) [16]byte {
	out := rotateLeft(input, rotation)
	out[len(out)-1] ^= constant
	block.Encrypt(out[:], out[:])
	subtle.XORBytes(out[:], out[:], opc[:])
	return out
}

// rotateLeft uses octets because the selected MILENAGE rotations are byte-aligned.
func rotateLeft(input [16]byte, octets int) [16]byte {
	var out [16]byte
	n := copy(out[:], input[octets:])
	copy(out[n:], input[:octets])
	return out
}
