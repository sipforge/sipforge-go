package sip_test

import (
	"bytes"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func BenchmarkMultipartCounted(b *testing.B) {
	entity, err := sip.NewMultipart(sip.MediaType{}, []byte("MixBench7"))
	if err != nil {
		b.Fatal(err)
	}
	content := bytes.Repeat([]byte{0x41, 0x00, 0x42, 0x0d}, 128)
	body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, content)
	if err != nil {
		b.Fatal(err)
	}
	for range 4 {
		part := sip.NewMultipartPart()
		if err := part.SetBody(body); err != nil {
			b.Fatal(err)
		}
		if err := entity.AppendPart(part); err != nil {
			b.Fatal(err)
		}
	}
	capacity, err := entity.RequiredCapacity()
	if err != nil {
		b.Fatal(err)
	}
	wire := make([]byte, capacity)
	n, err := entity.WriteToBuffer(wire)
	if err != nil {
		b.Fatal(err)
	}
	wire = wire[:n:n]
	media := entity.MediaType()
	b.Run("parse-four-binary-parts", func(b *testing.B) {
		b.SetBytes(int64(n))
		b.ReportAllocs()
		for b.Loop() {
			parsed, err := sip.ParseMultipart(wire, media)
			if err != nil || parsed.PartCount() != 4 {
				b.Fatalf("parse returned %v, %v", parsed, err)
			}
		}
	})
	b.Run("write-four-binary-parts", func(b *testing.B) {
		dst := make([]byte, capacity)
		b.SetBytes(int64(n))
		b.ReportAllocs()
		for b.Loop() {
			if written, err := entity.WriteToBuffer(dst); err != nil || written != n {
				b.Fatalf("write returned %d, %v", written, err)
			}
		}
	})
}
