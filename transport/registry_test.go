package transport_test

import (
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/transport"
)

func TestRegistryOrdersStreamsAndOldestEligibleRegistration(t *testing.T) {
	var registry transport.Registry[string]
	if registry.Len() != 0 || len(slices.Collect(registry.All())) != 0 ||
		len(slices.Collect(registry.Streams())) != 0 || len(registry.StreamSnapshot()) != 0 {
		t.Fatal("zero registry contains entries")
	}
	if item, ok := registry.Earliest(func(string) bool { return true }); item != "" || ok {
		t.Fatalf("earliest empty registration = (%q, %t)", item, ok)
	}

	firstUDP := registry.Register("udp-v4", false)
	firstStream := registry.Register("tcp-inbound", true)
	secondUDP := registry.Register("udp-v6", false)
	secondStream := registry.Register("tls-outbound", true)
	if firstUDP == 0 || firstUDP >= firstStream || firstStream >= secondUDP || secondUDP >= secondStream {
		t.Fatalf("generations did not increase with registration: %d %d %d %d", firstUDP, firstStream, secondUDP, secondStream)
	}
	if got := registry.Register("udp-v4", true); got != firstUDP {
		t.Fatalf("repeated registration got generation %d, want %d", got, firstUDP)
	}
	if got := slices.Sorted(registry.All()); registry.Len() != 4 ||
		!slices.Equal(got, []string{"tcp-inbound", "tls-outbound", "udp-v4", "udp-v6"}) {
		t.Fatalf("registry contains %v (length %d)", got, registry.Len())
	}
	if got, want := slices.Collect(registry.Streams()), []string{"tcp-inbound", "tls-outbound"}; !slices.Equal(got, want) {
		t.Fatalf("stream order = %v, want %v", got, want)
	}
	requireEarliest := func(want string, eligible func(string) bool) {
		t.Helper()
		got, ok := registry.Earliest(eligible)
		if !ok || got != want {
			t.Fatalf("earliest eligible registration = (%q, %t), want %q", got, ok, want)
		}
	}
	requireEarliest("udp-v4", func(string) bool { return true })
	requireEarliest("udp-v6", func(item string) bool { return item != "udp-v4" && item != "tcp-inbound" })

	snapshot := registry.StreamSnapshot()
	registry.Delete("tcp-inbound")
	registry.Delete("absent")
	newStream := registry.Register("tcp-inbound", true)
	if newStream <= secondStream {
		t.Fatalf("re-registered stream generation = %d, want greater than %d", newStream, secondStream)
	}
	if got, want := slices.Collect(registry.Streams()), []string{"tls-outbound", "tcp-inbound"}; !slices.Equal(got, want) {
		t.Fatalf("stream order after re-registration = %v, want %v", got, want)
	}
	if want := []string{"tcp-inbound", "tls-outbound"}; !slices.Equal(snapshot, want) {
		t.Fatalf("registry mutation changed snapshot to %v, want %v", snapshot, want)
	}
	snapshot[1] = "snapshot only"
	requireEarliest("tls-outbound", func(item string) bool { return item == "tcp-inbound" || item == "tls-outbound" })
	if got, want := registry.StreamSnapshot(), []string{"tls-outbound", "tcp-inbound"}; !slices.Equal(got, want) {
		t.Fatalf("mutated snapshot left registry streams %v, want %v", got, want)
	}
	registry.Delete("udp-v4")
	requireEarliest("udp-v6", func(string) bool { return true })
	if item, ok := registry.Earliest(func(string) bool { return false }); item != "" || ok {
		t.Fatalf("earliest for a rejecting filter = (%q, %t)", item, ok)
	}
}
