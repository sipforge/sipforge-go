package endpoint

import (
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func BenchmarkEndpointMessagePreparation(b *testing.B) {
	method, err := sip.NewMethod([]byte("OPTIONS"))
	if err != nil {
		b.Fatal(err)
	}
	spec := RequestSpec{
		Method:     method,
		TargetText: []byte("sip:server@example.net"),
		FromText:   []byte("<sip:client@example.net>;tag=client"),
		ToText:     []byte("<sip:server@example.net>"),
		CallIDText: []byte("bench@client.example.net"),
		CSeq:       42,
		HasCSeq:    true,
	}
	wire := []byte("OPTIONS sip:server@example.net SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP client.example.net;branch=z9hG4bK-prepare\r\n" +
		"From: <sip:client@example.net>;tag=client\r\nTo: <sip:server@example.net>\r\n" +
		"Call-ID: bench@client.example.net\r\nCSeq: 42 OPTIONS\r\nContent-Length: 0\r\n\r\n")
	for _, profile := range []struct {
		name        string
		diagnostics *ReferenceDiagnosticsOptions
	}{
		{name: "tracking-off"},
		{name: "tracking-on", diagnostics: &ReferenceDiagnosticsOptions{MaxEntries: 4, StackDepth: 4}},
	} {
		b.Run(profile.name, func(b *testing.B) {
			endpoint, err := NewEndpoint(Config{Name: "bench", ReferenceDiagnostics: profile.diagnostics})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() {
				if err := endpoint.Close(); err != nil {
					b.Error(err)
				}
			})
			b.Run("request", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					out, err := endpoint.NewRequest(spec)
					if err != nil {
						b.Fatal(err)
					}
					out.Release()
				}
			})
			b.Run("response", func(b *testing.B) {
				var scratch sip.Scratch
				in, err := endpoint.parseReceiveContext(wire, &scratch)
				if err != nil {
					b.Fatal(err)
				}
				first, err := endpoint.NewResponse(in, 486, "")
				if err != nil {
					b.Fatal(err)
				}
				first.Release()
				b.ReportAllocs()
				for b.Loop() {
					out, err := endpoint.NewResponse(in, 486, "")
					if err != nil {
						b.Fatal(err)
					}
					out.Release()
				}
			})
			b.Run("retain-release", func(b *testing.B) {
				out, err := endpoint.NewRequest(spec)
				if err != nil {
					b.Fatal(err)
				}
				defer out.Release()
				b.ReportAllocs()
				for b.Loop() {
					retained := out.Retain()
					if retained == nil {
						b.Fatal("retain failed")
					}
					retained.Release()
				}
			})
		})
	}
}
