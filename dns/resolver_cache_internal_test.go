package dns

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func testCacheKey(t *testing.T, name string, typ Type) cacheKey {
	t.Helper()
	var wire [maxWireName]byte
	encodedName := name
	if name == "" {
		encodedName = "."
	}
	size, err := encodeQueryName(&wire, encodedName)
	if err != nil {
		t.Fatal(err)
	}
	return cacheKeyFromWire(name, typ, wire[:size])
}

func TestResolverCacheKeysUseEncodedLabels(t *testing.T) {
	for _, candidate := range []struct {
		left, right string
		equal       bool
	}{
		{`\065.test`, "a.TEST", true},
		{`a\.`, `a\046`, true},
		{`a\..`, `a\046.`, true},
		{`a\.`, `a\..`, false},
		{`a\\.`, `a\092.`, true},
		{`a\\.`, `a\092`, false},
		{`a\\\.`, `a\092\046`, true},
		{"", ".", true},
	} {
		left := testCacheKey(t, candidate.left, TypeA)
		right := testCacheKey(t, candidate.right, TypeA)
		if (left == right) != candidate.equal {
			t.Errorf("keys for %q and %q are equal: %t, want %t", candidate.left, candidate.right, left == right, candidate.equal)
		}
	}
	var wire [maxWireName]byte
	size, err := encodeQueryName(&wire, `\065.test`)
	if err != nil {
		t.Fatal(err)
	}
	key := cacheKeyFromWire(`\065.test`, TypeA, wire[:size])
	clear(wire[:])
	if key != testCacheKey(t, "a.TEST", TypeA) || len(key.name) != size {
		t.Fatal("result did not retain an owned counted wire name")
	}
	var cache resolverCache
	now := time.Unix(900, 0)
	packet := &Packet{Flags: FlagResponse, Answers: []Record{{Name: `\065.test`, Type: TypeA, Class: ClassIN, TTL: 10}}}
	if err := cache.insert(packet, false, now, DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	if cache.lookup(testCacheKey(t, "a.TEST", TypeA), now) == nil || cache.lookup(testCacheKey(t, "a.test.", TypeA), now) != nil {
		t.Fatal("manual insertion used a different key from query lookup")
	}
}

func TestPrepareSettingsOwnsNormalizedPeersAndDistinguishesZeroTTLs(t *testing.T) {
	defaults := DefaultSettings()
	if defaults.RetryDelay != time.Second || defaults.Transmissions != 3 || defaults.MaxTTL != 5*time.Minute || defaults.NegativeTTL != 30*time.Second {
		t.Fatalf("default settings = %+v", defaults)
	}
	mapped := netip.MustParseAddrPort("[::ffff:127.0.0.1]:5353")
	ipv4 := netip.MustParseAddrPort("127.0.0.1:5353")
	ipv6 := netip.MustParseAddrPort("[::1]:5354")
	peers := []netip.AddrPort{mapped, ipv6}
	got, err := prepareSettings(Settings{Servers: peers})
	if err != nil {
		t.Fatal(err)
	}
	peers[0] = ipv6
	if !slices.Equal(got.Servers, []netip.AddrPort{ipv4, ipv6}) || got.RetryDelay != defaults.RetryDelay ||
		got.Transmissions != defaults.Transmissions || got.MaxTTL != 0 || got.NegativeTTL != 0 {
		t.Fatalf("prepared settings = %+v", got)
	}
	for _, candidate := range []struct {
		name     string
		settings Settings
	}{
		{"duplicate after normalizing", Settings{Servers: []netip.AddrPort{ipv4, mapped}}},
		{"unspecified address", Settings{Servers: []netip.AddrPort{netip.MustParseAddrPort("[::]:53")}}},
		{"multicast", Settings{Servers: []netip.AddrPort{netip.MustParseAddrPort("224.0.0.1:53")}}},
		{"broadcast", Settings{Servers: []netip.AddrPort{netip.MustParseAddrPort("255.255.255.255:53")}}},
		{"missing port", Settings{Servers: []netip.AddrPort{netip.MustParseAddrPort("127.0.0.1:0")}}},
		{"retry delay exceeds limit", Settings{RetryDelay: time.Minute + time.Millisecond}},
		{"transmissions exceed limit", Settings{Transmissions: 4}},
		{"negative positive lifetime", Settings{MaxTTL: -time.Second}},
		{"negative negative lifetime", Settings{NegativeTTL: -time.Second}},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			if _, err := prepareSettings(candidate.settings); err == nil {
				t.Fatal("invalid setting accepted")
			}
		})
	}
	if _, err := prepareSettings(Settings{Servers: make([]netip.AddrPort, maxResolverPeers+1)}); !errors.Is(err, ErrResolverLimit) {
		t.Fatalf("excess peers = %v", err)
	}
}

func TestResolverCacheOwnsManualPacketsAndExpiresAtAnswerMinimum(t *testing.T) {
	var cache resolverCache
	now := time.Unix(1000, 0)
	settings := Settings{MaxTTL: 5 * time.Second, NegativeTTL: 2 * time.Second}
	packet := &Packet{
		Flags:     FlagResponse,
		Questions: []Question{{Name: "original.example.test", Type: TypeA, Class: ClassIN}},
		Answers: []Record{
			{Name: "CAcHe.Example.test", Type: TypeA, Class: ClassIN, TTL: 1 << 31, Address: netip.MustParseAddr("192.0.2.1")},
			{Name: "cache.example.test", Type: TypeA, Class: ClassIN, TTL: 4, Address: netip.MustParseAddr("192.0.2.2")},
		},
		Additionals: []Record{{Name: "extra.example.test", Type: 65000, Class: ClassIN, TTL: 1, RData: []byte{2, 4, 8}}},
	}
	if err := cache.insert(packet, false, now, settings); err != nil {
		t.Fatal(err)
	}
	packet.Answers[0].Name = "changed.example.test"
	packet.Additionals[0].RData[0] = 9
	key := testCacheKey(t, "cAcHe.example.test", TypeA)
	if got := cache.lookup(key, now.Add(3*time.Second)); got == nil || got.Answers[0].Name != "CAcHe.Example.test" || got.Additionals[0].RData[0] != 2 {
		t.Fatalf("owned cached packet = %+v", got)
	}
	for _, wrong := range []cacheKey{testCacheKey(t, "cache.example.test.", TypeA), testCacheKey(t, "cache.example.test", TypeAAAA), testCacheKey(t, "original.example.test", TypeA)} {
		if got := cache.lookup(wrong, now); got != nil {
			t.Fatalf("wrong cache key matched %+v", got)
		}
	}
	if testCacheKey(t, "K.example.test", TypeA) == testCacheKey(t, "K.example.test", TypeA) {
		t.Fatal("cache key applied Unicode case folding")
	}
	if got := cache.lookup(key, now.Add(4*time.Second)); got != nil || cache.count() != 0 {
		t.Fatalf("answer minimum did not expire: %+v, count %d", got, cache.count())
	}
	packet.Answers = packet.Answers[:1]
	if err := cache.insert(packet, false, now, settings); err != nil {
		t.Fatal(err)
	}
	key = testCacheKey(t, "changed.example.test", TypeA)
	if cache.lookup(key, now.Add(4*time.Second)) == nil || cache.lookup(key, now.Add(5*time.Second)) != nil {
		t.Fatal("maximum lifetime did not cap an unsigned wire TTL")
	}
}

func TestResolverCacheRetainsOnlyApplicableEntriesAfterResetOrClear(t *testing.T) {
	var cache resolverCache
	now := time.Unix(1200, 0)
	settings := Settings{MaxTTL: 5 * time.Second, NegativeTTL: 8 * time.Second}
	const positiveName, negativeName = "positive.example.test", "negative.example.test"
	positiveKey := testCacheKey(t, positiveName, TypeA)
	negativeKey := testCacheKey(t, negativeName, TypeA)
	emptyKey := testCacheKey(t, "empty.example.test.", TypeA)
	permanentKey := testCacheKey(t, ".", TypeAAAA)
	positive := &Packet{Flags: FlagResponse, Answers: []Record{{Name: positiveName, Class: ClassIN, Type: TypeA, TTL: 10}}}
	negative := &Packet{Flags: FlagResponse | uint16(RCodeNameError), Answers: []Record{{Name: negativeName, Type: TypeCNAME, Class: ClassIN, TTL: 1, Target: "absent.example.test"}}}
	empty := &Packet{Flags: FlagResponse, Questions: []Question{{Name: "empty.example.test", Class: ClassIN, Type: TypeA}}}
	permanent := &Packet{Flags: FlagResponse, Questions: []Question{{Class: ClassIN, Type: TypeAAAA}}}
	if !cache.storeNetwork(positiveKey, positive, now, settings) || !cache.storeNetwork(negativeKey, negative, now, settings) ||
		!cache.storeNetwork(emptyKey, empty, now, settings) || cache.insert(permanent, true, now, settings) != nil {
		t.Fatal("could not store cache fixtures")
	}
	if cache.lookup(negativeKey, now.Add(7*time.Second)) == nil || cache.lookup(emptyKey, now.Add(7*time.Second)) == nil ||
		cache.lookup(testCacheKey(t, "empty.example.test", TypeA), now) != nil {
		t.Fatal("negative or empty answer used the positive TTL cap or lost the requested key")
	}
	cache.clear(true)
	if cache.count() != 2 || cache.lookup(positiveKey, now) == nil || cache.lookup(permanentKey, now) == nil {
		t.Fatalf("reset did not retain both answer-backed and permanent entries: %d", cache.count())
	}
	cache.clear(false)
	if cache.count() != 1 || cache.lookup(permanentKey, now.Add(time.Hour)) == nil || cache.lookup(positiveKey, now) != nil {
		t.Fatalf("clear did not retain only permanent entries: %d", cache.count())
	}
	var disabled resolverCache
	if !disabled.storeNetwork(positiveKey, positive, now, Settings{}) || disabled.insert(permanent, true, now, Settings{}) != nil ||
		disabled.insert(positive, false, now, Settings{}) != nil || disabled.count() != 0 {
		t.Fatalf("disabled cache retained data: %d", disabled.count())
	}
}

func TestResolverCacheCapacityProtectsPermanentEntries(t *testing.T) {
	var cache resolverCache
	now := time.Unix(1300, 0)
	settings := DefaultSettings()
	packet := func(name string) *Packet {
		return &Packet{Flags: FlagResponse, Answers: []Record{{Name: name, Type: TypeA, Class: ClassIN, TTL: 20}}}
	}
	for i := range resolverCacheEntries - 2 {
		if err := cache.insert(packet(fmt.Sprintf("permanent-%d.example.test", i)), true, now, settings); err != nil {
			t.Fatal(err)
		}
	}
	const finite = "finite.example.test"
	for _, name := range []string{finite, finite + "."} {
		if err := cache.insert(packet(name), false, now, settings); err != nil {
			t.Fatal(err)
		}
	}
	if err := cache.insert(packet("new.example.test"), true, now, settings); err != nil ||
		cache.lookup(testCacheKey(t, finite, TypeA), now) != nil || cache.lookup(testCacheKey(t, finite+".", TypeA), now) == nil {
		t.Fatalf("tied finite eviction did not select the undotted key: %v", err)
	}
	if err := cache.insert(packet("another.example.test"), true, now, settings); err != nil || cache.lookup(testCacheKey(t, finite+".", TypeA), now) != nil {
		t.Fatalf("permanent insert did not evict the remaining finite key: %v", err)
	}
	extra := packet("extra.example.test")
	if err := cache.insert(extra, true, now, settings); !errors.Is(err, ErrResolverLimit) || cache.storeNetwork(testCacheKey(t, extra.Answers[0].Name, TypeA), extra, now, settings) {
		t.Fatalf("cache accepted work beyond permanent capacity: %v", err)
	}
	const oldName = "permanent-0.example.test"
	oldKey := testCacheKey(t, oldName, TypeA)
	newData := packet(oldName)
	newData.ID = 42
	if !cache.storeNetwork(oldKey, newData, now, settings) || cache.lookup(oldKey, now).ID == newData.ID {
		t.Fatal("network response displaced a permanent entry")
	}
	if err := cache.insert(newData, true, now, settings); err != nil || cache.lookup(oldKey, now).ID != newData.ID || cache.count() != resolverCacheEntries {
		t.Fatalf("manual same-key replacement failed: %v", err)
	}
}

func TestResolverCacheEnforcesByteBudget(t *testing.T) {
	var cache resolverCache
	now := time.Unix(1400, 0)
	settings := DefaultSettings()
	payload := make([]byte, resolverCacheEntryBytes-2048)
	packet := &Packet{Flags: FlagResponse, Answers: []Record{{Name: "sized-0.example.test", Type: 65000, Class: ClassIN, RData: payload}}}
	for i := range resolverCacheBytes / resolverCacheEntryBytes {
		packet.Answers[0].Name = fmt.Sprintf("sized-%d.example.test", i)
		if err := cache.insert(packet, true, now, settings); err != nil {
			t.Fatal(err)
		}
	}
	packet.Answers[0].Name = "sized-over-budget.example.test"
	if err := cache.insert(packet, true, now, settings); !errors.Is(err, ErrResolverLimit) || cache.bytes > resolverCacheBytes {
		t.Fatalf("total cache byte limit = %d, insert %v", cache.bytes, err)
	}
	cache = resolverCache{}
	packet.Answers[0].RData = make([]byte, resolverCacheEntryBytes)
	if err := cache.insert(packet, true, now, settings); !errors.Is(err, ErrResolverLimit) || cache.count() != 0 {
		t.Fatalf("per-entry cache byte limit = %d, insert %v", cache.bytes, err)
	}
}
