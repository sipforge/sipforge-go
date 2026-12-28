package transaction_test

import (
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func BenchmarkTransactionIndex(b *testing.B) {
	method, err := sip.NewMethod([]byte("OPTIONS"))
	if err != nil {
		b.Fatal(err)
	}
	spec := sipforge.RequestSpec{
		Method:     method,
		TargetText: []byte("sip:server.example.test"),
		FromText:   []byte("<sip:client.example.test>;tag=client"),
		ToText:     []byte("<sip:server.example.test>"),
		CallIDText: []byte("index@client.example.test"),
		CSeq:       42,
		HasCSeq:    true,
	}
	b.Run("registered lookup", func(b *testing.B) {
		endpoint := benchmarkTransactionEndpoint(b)
		const count = 128
		keys := make([]transaction.Key, 0, count)
		for i := range count {
			out, err := endpoint.NewRequest(spec)
			if err != nil {
				b.Fatal(err)
			}
			if err := out.Message().SetTopViaBranch([]byte(fmt.Sprintf("z9hG4bK-index-%d", i))); err != nil {
				out.Release()
				b.Fatal(err)
			}
			tx, err := endpoint.NewClientTransaction(out, nil)
			out.Release()
			if err != nil {
				b.Fatal(err)
			}
			keys = append(keys, tx.Info().Key)
			tx.Release()
		}
		b.ReportAllocs()
		next := 0
		for b.Loop() {
			tx := endpoint.FindTransaction(keys[next])
			if tx == nil {
				b.Fatal("registered transaction absent")
			}
			tx.Release()
			next = (next + 1) % count
		}
	})
	b.Run("register and retire", func(b *testing.B) {
		endpoint := benchmarkTransactionEndpoint(b)
		out, err := endpoint.NewRequest(spec)
		if err != nil {
			b.Fatal(err)
		}
		defer out.Release()
		if err := out.Message().SetTopViaBranch([]byte("z9hG4bK-bench-registration")); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			tx, err := endpoint.NewClientTransaction(out, nil)
			if err != nil {
				b.Fatal(err)
			}
			if err := tx.Terminate(487); err != nil {
				tx.Release()
				b.Fatal(err)
			}
			tx.Release()
		}
	})
}

func benchmarkTransactionEndpoint(b *testing.B) *sipforge.Endpoint {
	b.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{Name: "transaction-index-bench", EnableTransactions: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			b.Error(err)
		}
	})
	return endpoint
}
