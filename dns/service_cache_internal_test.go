package dns

import (
	"net/netip"
	"testing"
	"time"
)

func TestServiceCachePreservesRawPacketAndRefreshesAdditionalFamilies(t *testing.T) {
	now := time.Unix(100, 0)
	base := "service.test"
	target := "target.test"
	key := cacheKeyFromWire(base, TypeSRV, []byte("\x07service\x04test\x00"))
	packet := &Packet{
		Flags: FlagResponse,
		Answers: []Record{{
			Name: base, Type: TypeSRV, Class: ClassIN, TTL: 60, SRV: SRVData{Target: target, Port: 5060},
		}},
		Additionals: []Record{
			{Name: target, Type: TypeA, Class: ClassIN, TTL: 1, Address: netip.MustParseAddr("192.0.2.1")},
			{Name: "Target.test", Type: TypeA, Class: ClassIN, TTL: 30, Address: netip.MustParseAddr("192.0.2.2")},
			{Name: target, Type: TypeAAAA, Class: ClassIN, TTL: 4, Address: netip.MustParseAddr("2001:db8::1")},
			{Name: target, Type: TypePTR, Class: ClassIN, TTL: 0, Target: "other.test"},
			{Name: "other.test", Type: TypeA, Class: ClassIN, TTL: 30, Address: netip.MustParseAddr("192.0.2.3")},
		},
	}
	var cache resolverCache
	settings := DefaultSettings()
	if !cache.storeNetwork(key, packet, now, settings) {
		t.Fatal("could not cache the SRV packet")
	}
	later := now.Add(time.Second)
	entry := cache.lookupEntry(key, later)
	got := entry.packetForQuery(later, true)
	if len(got.Answers) != 1 || len(got.Additionals) != 3 || got.Additionals[0].Type != TypeAAAA ||
		got.Additionals[1].Type != TypePTR || got.Additionals[2].Name != "other.test" {
		t.Fatalf("cached service view filtered the wrong records: %+v", got)
	}
	if len(entry.packetForQuery(later, false).Additionals) != 5 {
		t.Fatal("ordinary packet cache lost an Additional record")
	}
	if err := cache.insert(packet, true, now, settings); err != nil {
		t.Fatal(err)
	}
	if got := cache.lookupEntry(key, later).packetForQuery(later, true); len(got.Additionals) != 5 {
		t.Fatalf("permanent entry changed its Additional records: %+v", got)
	}
}
