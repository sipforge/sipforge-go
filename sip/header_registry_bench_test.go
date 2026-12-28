package sip_test

import (
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func BenchmarkHeaderRegistry(b *testing.B) {
	name := []byte("X-Example-Count")
	registry, err := sip.NewHeaderRegistry([]sip.HeaderParserRegistration{{
		Name:  string(name),
		Alias: "xc",
		Parse: func(value []byte) (sip.Header, int, error) {
			header, err := sip.BorrowGenericHeader(name, value)
			return header, len(value), err
		},
	}})
	if err != nil {
		b.Fatal(err)
	}
	wire := []byte(benchmarkOptionsEnvelope[:len(benchmarkOptionsEnvelope)-2] +
		"X-Example-Count: 17\r\nXC: 18\r\n\r\n")
	for _, fixture := range []struct {
		name     string
		registry *sip.HeaderRegistry
	}{
		{name: "generic"},
		{name: "configured", registry: registry},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			parser := sip.NewParser(sip.ParserOptions{HeaderRegistry: fixture.registry})
			var scratch sip.Scratch
			warm, err := parser.Parse(wire, &scratch)
			if err != nil || warm.HeaderCount() != 9 {
				b.Fatalf("warm parse got %d headers, %v", warm.HeaderCount(), err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(wire)))
			for b.Loop() {
				message, err := parser.Parse(wire, &scratch)
				if err != nil || message.HeaderCount() != 9 {
					b.Fatalf("parse got %d headers, %v", message.HeaderCount(), err)
				}
			}
		})
	}
}
