package endpoint

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"strings"
	"testing"
)

func TestLegacyDigestCountedOutput(t *testing.T) {
	for _, algorithm := range []struct {
		name                       string
		newHash                    func() hash.Hash
		size                       int
		empty, abc, binary, second string
	}{
		{
			"MD5", md5.New, 16,
			"d41d8cd98f00b204e9800998ecf8427e",
			"900150983cd24fb0d6963f7d28e17f72",
			"4117754a5f516e36f34887b8a75534f7",
			"5b49b515f3173e4540b7d39bb57a4482",
		},
		{
			"SHA-1", sha1.New, 20,
			"da39a3ee5e6b4b0d3255bfef95601890afd80709",
			"a9993e364706816aba3e25717850c26c9cd0d89d",
			"ba0891b0c4a9f175a49079852df2625b345df926",
			"4b3aed5f9fe40159b499536fb8a10cdf3bc62b4c",
		},
	} {
		t.Run(algorithm.name, func(t *testing.T) {
			h := algorithm.newHash()
			requireIntegritySum(t, h, algorithm.size, algorithm.empty)

			const ascii = "abc"
			text, textBacking := newGuardedIntegrityInput(ascii)
			writeIntegrityInput(t, h, text)
			requireIntegritySum(t, h, algorithm.size, algorithm.abc)
			requireIntegrityInput(t, ascii, textBacking)

			h.Reset()
			const second = "Hi There"
			writeIntegrityInput(t, h, []byte(second))
			resetSum := requireIntegritySum(t, h, algorithm.size, algorithm.second)
			fresh := algorithm.newHash()
			writeIntegrityInput(t, fresh, []byte(second))
			if !bytes.Equal(resetSum, fresh.Sum(nil)) {
				t.Fatal("reset and fresh digests differ")
			}

			const binary = "\xFB\xFF\x00"
			input, inputBacking := newGuardedIntegrityInput(binary)
			h.Reset()
			writeIntegrityInput(t, h, input[:1:1])
			writeIntegrityInput(t, h, input[1:1:1])
			writeIntegrityInput(t, h, input[1:])
			incremental := requireIntegritySum(t, h, algorithm.size, algorithm.binary)

			single := algorithm.newHash()
			writeIntegrityInput(t, single, input)
			if !bytes.Equal(incremental, single.Sum(nil)) {
				t.Fatal("incremental and single-write digests differ")
			}
			requireIntegrityInput(t, binary, inputBacking)
		})
	}
}

func TestLegacyHMACCountedOutput(t *testing.T) {
	const longKeyMessage = "Test Using Larger Than Block-Size Key - Hash Key First"
	for _, tc := range []struct {
		name, keyMD5, keySHA1, message string
		chunks                         []int
		expectedMD5, expectedSHA1      string
	}{
		{
			name: "RFC 2202 case 1", keyMD5: strings.Repeat("\x0B", 16), keySHA1: strings.Repeat("\x0B", 20),
			message: "Hi There", chunks: []int{2, 0, 6},
			expectedMD5: "9294727a3638bb1c13f48ef8158bfc9d", expectedSHA1: "b617318655057264e28bc0b6fb378c8ef146be00",
		},
		{
			name:        "empty key and message",
			expectedMD5: "74e6f7298a9c2d168935f58c001bad88", expectedSHA1: "fbdb1d1b18aa6c08324b7d64b71fb76370690e1d",
		},
		{
			name: "counted binary key and message", keyMD5: "\x00\xFF\x80", keySHA1: "\x00\xFF\x80",
			message: "\xFB\xFF\x00", chunks: []int{2, 0, 1},
			expectedMD5: "4f3845335b453083e871793741156254", expectedSHA1: "217bdd101b763d7e14c8f49ac70194a4bcb07818",
		},
		{
			name: "block-sized key", keyMD5: strings.Repeat("\xAA", 64), keySHA1: strings.Repeat("\xAA", 64),
			message: "abc", chunks: []int{1, 2},
			expectedMD5: "81a6963c6f25e3002c2372247c99ecb1", expectedSHA1: "c8ac140f19c8efb2881da4546329460847217eba",
		},
		{
			name: "one byte beyond the key block", keyMD5: strings.Repeat("\xAA", 65), keySHA1: strings.Repeat("\xAA", 65),
			message: "abc", chunks: []int{1, 2},
			expectedMD5: "f962fb84546b784c85ce2fd0d005514a", expectedSHA1: "10f3fcd6d8720e551b639cbc84f8436a17d0498c",
		},
		{
			name: "RFC 2202 case 6", keyMD5: strings.Repeat("\xAA", 80), keySHA1: strings.Repeat("\xAA", 80),
			message: longKeyMessage, chunks: []int{10, 0, len(longKeyMessage) - 10},
			expectedMD5: "6b1ab7fe4bd7bf8f0b62e6ce61b9d0cd", expectedSHA1: "aa4ae5e15272d00e95705637ce8a3b55ed402112",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, algorithm := range []struct {
				name, key, expected string
				newHash             func() hash.Hash
				size                int
			}{
				{"MD5", tc.keyMD5, tc.expectedMD5, md5.New, 16},
				{"SHA-1", tc.keySHA1, tc.expectedSHA1, sha1.New, 20},
			} {
				t.Run(algorithm.name, func(t *testing.T) {
					key, keyBacking := newGuardedIntegrityInput(algorithm.key)
					message, messageBacking := newGuardedIntegrityInput(tc.message)
					single := hmac.New(algorithm.newHash, key)
					writeIntegrityInput(t, single, message)
					singleSum := requireIntegritySum(t, single, algorithm.size, algorithm.expected)

					incremental := hmac.New(algorithm.newHash, key)
					offset := 0
					for _, count := range tc.chunks {
						end := offset + count
						writeIntegrityInput(t, incremental, message[offset:end:end])
						offset = end
					}
					if offset != len(message) {
						t.Fatalf("incremental fixture feeds %d of %d bytes", offset, len(message))
					}
					chunked := requireIntegritySum(t, incremental, algorithm.size, algorithm.expected)
					if !bytes.Equal(singleSum, chunked) {
						t.Fatal("incremental and single-write HMAC results differ")
					}
					if len(key) == single.BlockSize()+1 {
						keyHash := algorithm.newHash()
						writeIntegrityInput(t, keyHash, key)
						reduced := hmac.New(algorithm.newHash, keyHash.Sum(nil))
						writeIntegrityInput(t, reduced, message)
						if !bytes.Equal(singleSum, reduced.Sum(nil)) {
							t.Fatal("long-key result differs with its RFC 2104 key normalization")
						}
					}
					requireIntegrityInput(t, algorithm.key, keyBacking)
					requireIntegrityInput(t, tc.message, messageBacking)
				})
			}
		})
	}
}

func TestLegacyHMACResetAndKeyChange(t *testing.T) {
	for _, algorithm := range []struct {
		name          string
		newHash       func() hash.Hash
		size          int
		first, second string
	}{
		{"MD5", md5.New, 16, "610f6f368818f29cec82f8946ec4eaae", "e852b2a2772d8cfa129385be215bcf2b"},
		{"SHA-1", sha1.New, 20, "04405c0780ae36bec35ccda4376ce4ca6ace77a0", "ce0ab219512665bfd623a7ea44852add750be7e3"},
	} {
		t.Run(algorithm.name, func(t *testing.T) {
			const firstMessage, secondMessage = "abc", "Hi There"
			h := hmac.New(algorithm.newHash, []byte("first"))
			writeIntegrityInput(t, h, []byte(firstMessage))
			requireIntegritySum(t, h, algorithm.size, algorithm.first)

			h.Reset()
			writeIntegrityInput(t, h, []byte(firstMessage))
			requireIntegritySum(t, h, algorithm.size, algorithm.first)

			h = hmac.New(algorithm.newHash, []byte("second"))
			writeIntegrityInput(t, h, []byte(secondMessage))
			updated := requireIntegritySum(t, h, algorithm.size, algorithm.second)
			fresh := hmac.New(algorithm.newHash, []byte("second"))
			writeIntegrityInput(t, fresh, []byte(secondMessage))
			if !bytes.Equal(updated, fresh.Sum(nil)) {
				t.Fatal("reinitialized HMAC differs from a fresh calculation with the changed key")
			}
		})
	}
}

func TestStandardBase64CountedStorage(t *testing.T) {
	encoding := base64.StdEncoding
	for _, tc := range []struct {
		name, raw, encoded string
	}{
		{"double padding", "f", "Zg=="},
		{"single padding", "fo", "Zm8="},
		{"standard alphabet and final zero", "\xFB\xFF\x00", "+/8A"},
		{"binary partial group", "\xFB\xFF", "+/8="},
		{"two full groups", "\xFB\xFF\x00abc", "+/8AYWJj"},
		{"multiple groups with double padding", "\xFB\xFF\x00abcd", "+/8AYWJjZA=="},
		{"multiple groups with single padding", "\xFB\xFF\x00abcde", "+/8AYWJjZGU="},
		{"no line wrapping", strings.Repeat("\x00", 60), strings.Repeat("A", 80)},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, capacity := range []struct {
				name           string
				encode, decode int
			}{
				{"documented capacity", encoding.EncodedLen(len(tc.raw)), encoding.DecodedLen(len(tc.encoded))},
				{"spare writable space", max(16, encoding.EncodedLen(len(tc.raw))+3), max(16, encoding.DecodedLen(len(tc.encoded))+3)},
			} {
				t.Run(capacity.name, func(t *testing.T) {
					input, inputBacking := newGuardedIntegrityInput(tc.raw)
					dst, encodingBacking := newGuardedIntegrityOutput(capacity.encode)
					encoded := encoding.AppendEncode(dst, input)
					requireIntegrityOutput(t, encodingBacking, encoded, []byte(tc.encoded))
					requireIntegrityInput(t, tc.raw, inputBacking)

					dst, decodingBacking := newGuardedIntegrityOutput(capacity.decode)
					decoded, err := encoding.AppendDecode(dst, encoded[:len(encoded):len(encoded)])
					if err != nil {
						t.Fatal(err)
					}
					requireIntegrityOutput(t, decodingBacking, decoded, []byte(tc.raw))
					requireIntegrityOutput(t, encodingBacking, encoded, []byte(tc.encoded))
				})
			}
		})
	}
}

const integrityDestinationGuard = 3

func newGuardedIntegrityInput(input string) (counted, backing []byte) {
	backing = []byte("\xC3" + input + "\x79")
	end := len(backing) - 1
	return backing[1:end:end], backing
}

func requireIntegrityInput(t *testing.T, input string, backing []byte) {
	t.Helper()
	if got, want := string(backing), "\xC3"+input+"\x79"; got != want {
		t.Fatalf("input and guards = %x, want %x", got, want)
	}
}

func newGuardedIntegrityOutput(capacity int) (counted, backing []byte) {
	const guard = integrityDestinationGuard
	backing = bytes.Repeat([]byte{0xA5}, capacity+2*guard)
	return backing[guard : guard : guard+capacity], backing
}

func requireIntegrityOutput(t *testing.T, backing, got, want []byte) {
	t.Helper()
	const guard = integrityDestinationGuard
	if !bytes.Equal(got, want) {
		t.Fatalf("output = %x (%d bytes), want %x (%d bytes)", got, len(got), want, len(want))
	}
	if len(got) > 0 && &got[0] != &backing[guard] {
		t.Fatal("output did not use the caller's supplied storage")
	}
	expected := bytes.Repeat([]byte{0xA5}, len(backing))
	copy(expected[guard:len(expected)-guard], want)
	if !bytes.Equal(backing, expected) {
		t.Fatalf("output backing = %x, want %x", backing, expected)
	}
}

func writeIntegrityInput(t *testing.T, h hash.Hash, data []byte) {
	t.Helper()
	if n, err := h.Write(data); err != nil || n != len(data) {
		t.Fatalf("write = (%d, %v), want (%d, nil)", n, err, len(data))
	}
}

func requireIntegritySum(t *testing.T, h hash.Hash, size int, expected string) []byte {
	t.Helper()
	want, err := hex.DecodeString(expected)
	if err != nil || len(want) != size {
		t.Fatalf("invalid digest fixture %q for size %d: %v", expected, size, err)
	}
	dst, backing := newGuardedIntegrityOutput(size + 5)
	got := h.Sum(dst)
	requireIntegrityOutput(t, backing, got, want)
	return got
}
