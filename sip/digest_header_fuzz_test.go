package sip

import (
	"slices"
	"testing"
)

func FuzzDigestHeaderRoundTrip(f *testing.F) {
	f.Add(byte(0), []byte(`Digest realm="example.test", nonce="sample", qop="auth,auth-int", algorithm=SHA-256`))
	f.Add(byte(1), []byte(`Digest realm="proxy.test", nonce="sample", stale=true, extension="a,\"b"`))
	f.Add(byte(2), []byte(`Digest username="user", realm="example.test", uri="sip:service@example.test", response=""`))
	f.Add(byte(3), []byte(`Digest uri="sip:service@example.test", nc=00000001, qop=auth`))
	f.Add(byte(0), []byte(`Digest realm="mobile.example.test", nonce="synthetic", algorithm=AKAv1-MD5`))
	f.Add(byte(2), []byte(`Digest username="user", realm="mobile.example.test", uri="sip:service@example.test", response="00112233445566778899aabbccddeeff", algorithm=AKAv2-MD5`))
	names := [...]string{"WWW-Authenticate", "Proxy-Authenticate", "Authorization", "Proxy-Authorization"}
	f.Fuzz(func(t *testing.T, role byte, value []byte) {
		if len(value) > 4096 {
			return
		}
		name := []byte(names[int(role)%len(names)])
		header, _, err := ParseHeaderValue(name, value)
		if err != nil {
			return
		}
		field, ok := header.Digest()
		if !ok {
			return
		}
		copied := header.Clone()
		canonical, err := NewDigestHeader(copied.Type(), field.Parameters()...)
		if err != nil {
			t.Fatal(err)
		}
		reparsed, n, err := ParseHeaderValue(canonical.Name(), canonical.Value())
		if err != nil || n != len(canonical.Value()) || reparsed.Type() != header.Type() {
			t.Fatalf("reparse: consumed %d, kind %d, error %v", n, reparsed.Type(), err)
		}
		next, ok := reparsed.Digest()
		if !ok || !slices.Equal(field.Parameters(), next.Parameters()) {
			t.Fatal("parameters changed after round trip")
		}
	})
}
