package milenage_test

import (
	"encoding/hex"
	"testing"

	"github.com/sipforge/sipforge-go/internal/milenage"
)

type conformanceVector struct {
	name                   string
	key, opc, challenge    string
	sequence, amf, ak, mac string
	res, ck, ik            string
}

// Public synthetic inputs and outputs from ETSI TS 135 208 V16.0.0,
// sections 4.3.1 and 4.3.3.
// https://www.etsi.org/deliver/etsi_ts/135200_135299/135208/16.00.00_60/ts_135208v160000p.pdf
var conformanceVectors = [...]conformanceVector{
	{
		name: "Set-1",
		key:  "465b5ce8b199b49faa5f0a2ee238a6bc", opc: "cd63cb71954a9f4e48a5994e37a02baf",
		challenge: "23553cbe9637a89d218ae64dae47bf35",
		sequence:  "ff9bb4d0b607", amf: "b9b9", ak: "aa689c648370", mac: "4a9ffac354dfafb3",
		res: "a54211d5e3ba50bf", ck: "b40ba9a3c58b2a05bbf0d987b21bf8cb", ik: "f769bcd751044604127672711c6d3441",
	},
	{
		name: "Set-3",
		key:  "fec86ba6eb707ed08905757b1bb44b8f", opc: "1006020f0a478bf6b699f15c062e42b3",
		challenge: "9f7c8d021accf4db213ccff0c7f71a6a",
		sequence:  "9d0277595ffc", amf: "725c", ak: "33484dc2136b", mac: "9cabc3e99baf7281",
		res: "8011c48c0c214ed2", ck: "5dbdbb2954e8f3cde665b046179a5098", ik: "59a92d3b476a0443487055cf88b2307b",
	},
}

type authenticationInputs struct {
	key, opc, challenge, autn [16]byte
}

func decodeConformanceBytes(t *testing.T, dst []byte, src string) {
	t.Helper()
	if len(src) != hex.EncodedLen(len(dst)) {
		t.Fatalf("conformance input has %d hex characters, want %d", len(src), hex.EncodedLen(len(dst)))
	}
	if _, err := hex.Decode(dst, []byte(src)); err != nil {
		t.Fatalf("invalid conformance input: %v", err)
	}
}

func conformanceInputs(t *testing.T, vector conformanceVector) (authenticationInputs, milenage.Result) {
	t.Helper()
	var in authenticationInputs
	var want milenage.Result
	decodeConformanceBytes(t, in.key[:], vector.key)
	decodeConformanceBytes(t, in.opc[:], vector.opc)
	decodeConformanceBytes(t, in.challenge[:], vector.challenge)
	decodeConformanceBytes(t, want.Sequence[:], vector.sequence)
	decodeConformanceBytes(t, want.RES[:], vector.res)
	decodeConformanceBytes(t, want.CK[:], vector.ck)
	decodeConformanceBytes(t, want.IK[:], vector.ik)

	// Build the token using the published AK and MAC, independent of the
	// implementation under test. The first six octets carry masked SQN.
	decodeConformanceBytes(t, in.autn[:6], vector.ak)
	for i, octet := range want.Sequence {
		in.autn[i] ^= octet
	}
	decodeConformanceBytes(t, in.autn[6:8], vector.amf)
	decodeConformanceBytes(t, in.autn[8:], vector.mac)
	return in, want
}

func TestAuthenticateConformance(t *testing.T) {
	t.Parallel()
	for _, vector := range conformanceVectors {
		t.Run(vector.name, func(t *testing.T) {
			in, want := conformanceInputs(t, vector)
			got, err := milenage.Authenticate(in.key, in.opc, in.challenge, in.autn)
			if err != nil {
				t.Fatalf("authenticate published token: %v", err)
			}
			if got != want {
				t.Fatalf("derived result = %+x, want %+x", got, want)
			}
		})
	}
}

func TestAuthenticateRejectsChangedInputsWithoutDerivedData(t *testing.T) {
	t.Parallel()
	original, _ := conformanceInputs(t, conformanceVectors[0])
	for _, tc := range []struct {
		name   string
		change func(*authenticationInputs)
	}{
		{"MAC", func(in *authenticationInputs) { in.autn[15] ^= 1 }},
		{"masked-sequence", func(in *authenticationInputs) { in.autn[5] ^= 1 }},
		{"AMF", func(in *authenticationInputs) { in.autn[7] ^= 1 }},
		{"RAND", func(in *authenticationInputs) { in.challenge[0] ^= 1 }},
		{"key", func(in *authenticationInputs) { in.key[0] ^= 1 }},
		{"OPc", func(in *authenticationInputs) { in.opc[0] ^= 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := original
			tc.change(&in)
			got, err := milenage.Authenticate(in.key, in.opc, in.challenge, in.autn)
			if err == nil {
				t.Fatal("authentication accepted the changed input")
			}
			if got != (milenage.Result{}) {
				t.Fatal("authentication returned derived data on rejection")
			}
		})
	}
}
