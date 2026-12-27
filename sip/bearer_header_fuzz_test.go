package sip

import (
	"bytes"
	"testing"
)

func FuzzBearerHeaderRoundTrip(f *testing.F) {
	f.Add(byte(0), []byte(`Bearer realm="origin.example", scope="register"`))
	f.Add(byte(1), []byte(`Bearer`))
	f.Add(byte(2), []byte(`Bearer token="synthetic", username="test", realm="origin.example"`))
	f.Add(byte(3), []byte(`Bearer token="synthetic", username="a\\b\"c", realm="proxy.example"`))
	f.Add(byte(2), []byte(`Bearer opaque-token`))

	names := [...]string{"WWW-Authenticate", "Proxy-Authenticate", "Authorization", "Proxy-Authorization"}
	f.Fuzz(func(t *testing.T, role byte, value []byte) {
		if len(value) > 4096 {
			return
		}
		source := bytes.Clone(value)
		header, _, err := ParseHeaderValue([]byte(names[int(role)%len(names)]), source)
		if err != nil {
			return
		}
		field, ok := header.Bearer()
		if !ok {
			return
		}
		cloned := header.Clone()
		clear(source)
		reparsed, size, err := ParseHeaderValue(cloned.WireName(), cloned.Value())
		if err != nil || size != len(cloned.Value()) || reparsed.Type() != header.Type() {
			t.Fatalf("reparse: consumed %d, kind %d, error %v", size, reparsed.Type(), err)
		}
		if next, ok := reparsed.Bearer(); !ok || field != next {
			t.Fatal("Bearer parameters changed after copying and reparsing")
		}
	})
}
