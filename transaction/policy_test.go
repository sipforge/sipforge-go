package transaction_test

import (
	"math"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func TestDeriveKeyNormalizesServerIdentity(t *testing.T) {
	const originalBranch = "z9hG4bK-EdgeProof"
	const foldedBranch = "z9hg4bk-edgeproof"
	method := policyMethod(t, "X-Probe")
	mapped := policyVia(t, "SIP/2.0/TLS [::ffff:192.0.2.34];branch="+originalBranch)
	key, spelling, err := transaction.DeriveKey(mapped, transaction.ServerRole, method)
	if err != nil {
		t.Fatal(err)
	}
	if spelling != originalBranch || key.Role() != transaction.ServerRole ||
		key.Branch() != foldedBranch || key.Method() != "X-Probe" ||
		key.SentByHost() != "192.0.2.34" || key.SentByPort() != 5061 {
		t.Fatalf("derived key %v, original branch %q", key, spelling)
	}

	equivalent := policyVia(t, "SIP/2.0/TLS 192.0.2.34:5061;branch=z9hG4bK-edgeproof")
	otherPort := policyVia(t, "SIP/2.0/TLS 192.0.2.34:5070;branch="+originalBranch)
	keys := map[transaction.Key]bool{key: true}
	for _, tc := range []struct {
		name   string
		via    *sip.ViaHeader
		role   transaction.Role
		method sip.Method
		match  bool
	}{
		{"mapped host and implicit TLS port", equivalent, transaction.ServerRole, method, true},
		{"sent-by port", otherPort, transaction.ServerRole, method, false},
		{"method spelling", equivalent, transaction.ServerRole, policyMethod(t, "X-PROBE"), false},
		{"local role", equivalent, transaction.ClientRole, method, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := transaction.DeriveKey(tc.via, tc.role, tc.method)
			if err != nil {
				t.Fatal(err)
			}
			if keys[got] != tc.match {
				t.Fatalf("key %v, matches %v, want %v", got, keys[got], tc.match)
			}
		})
	}
}

func TestDeriveKeyClientIgnoresSentBy(t *testing.T) {
	method := policyMethod(t, "OPTIONS")
	first, _, err := transaction.DeriveKey(
		policyVia(t, "SIP/2.0/UDP First.Example.test:5081;branch=z9hG4bK-Case"),
		transaction.ClientRole, method,
	)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := transaction.DeriveKey(
		policyVia(t, "SIP/2.0/TCP Different.Example.test:5082;branch=z9hG4bK-case"),
		transaction.ClientRole, method,
	)
	if err != nil {
		t.Fatal(err)
	}
	if first != second || first.Role() != transaction.ClientRole ||
		first.SentByHost() != "" || first.SentByPort() != 0 {
		t.Fatalf("client keys %v and %v, want one identity without sent-by", first, second)
	}
}

func TestDeriveKeyRejectsInvalidIdentity(t *testing.T) {
	method := policyMethod(t, "OPTIONS")
	for _, tc := range []struct {
		name string
		via  *sip.ViaHeader
		role transaction.Role
	}{
		{"missing branch", policyVia(t, "SIP/2.0/UDP edge.example.test"), transaction.ClientRole},
		{"server branch without magic cookie", policyVia(t, "SIP/2.0/UDP edge.example.test;branch=legacy"), transaction.ServerRole},
		{"unknown role", policyVia(t, "SIP/2.0/UDP edge.example.test;branch=z9hG4bK-unknown"), transaction.Role(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := transaction.DeriveKey(tc.via, tc.role, method); err == nil {
				t.Fatal("invalid identity was accepted")
			}
		})
	}
}

func TestTimersDefaultsAndPartialUpdate(t *testing.T) {
	defaults := transaction.DefaultTimers()
	original := transaction.Timers{T1: 500 * time.Millisecond, T2: 4 * time.Second, T4: 5 * time.Second, TD: 32 * time.Second}
	if defaults != original {
		t.Fatalf("defaults %v, want %v", defaults, original)
	}
	if got, want := defaults.TryingDelay(), 3500*time.Millisecond; got != want {
		t.Fatalf("default Trying delay %s, want %s", got, want)
	}
	configured, err := defaults.Update(transaction.Timers{T1: time.Second, TD: 24 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	want := transaction.Timers{T1: time.Second, T2: 4 * time.Second, T4: 5 * time.Second, TD: 24 * time.Second}
	if configured != want || defaults != original {
		t.Fatalf("updated timers %v, previous timers %v, want %v and %v", configured, defaults, want, original)
	}
	if got, want := configured.TryingDelay(), 3*time.Second; got != want {
		t.Fatalf("updated Trying delay %s, want %s", got, want)
	}
	unchanged, err := configured.Update(transaction.Timers{})
	if err != nil || unchanged != configured {
		t.Fatalf("zero update returned %v, %v, want %v", unchanged, err, configured)
	}
}

func TestTimersRejectInvalidUpdates(t *testing.T) {
	base := transaction.DefaultTimers()
	for _, tc := range []struct {
		name   string
		update transaction.Timers
	}{
		{"negative T1", transaction.Timers{T1: -time.Nanosecond}},
		{"negative T2", transaction.Timers{T2: -time.Nanosecond}},
		{"negative T4", transaction.Timers{T4: -time.Nanosecond}},
		{"negative TD", transaction.Timers{TD: -time.Nanosecond}},
		{"T1 above T2", transaction.Timers{T1: 5 * time.Second}},
		{"Trying delay overflows", transaction.Timers{T1: math.MaxInt64/3 + 1, T2: math.MaxInt64}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := base.Update(tc.update); err == nil {
				t.Fatalf("invalid update %v was accepted", tc.update)
			}
		})
	}
}

func policyVia(t *testing.T, value string) *sip.ViaHeader {
	t.Helper()
	header, _, err := sip.ParseHeaderValue([]byte("Via"), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	via, ok := header.Via()
	if !ok {
		t.Fatalf("fixture %q did not yield a typed Via", value)
	}
	return via
}

func policyMethod(t *testing.T, token string) sip.Method {
	t.Helper()
	method, err := sip.BorrowMethod([]byte(token))
	if err != nil {
		t.Fatal(err)
	}
	return method
}
