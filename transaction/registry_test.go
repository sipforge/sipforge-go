package transaction_test

import (
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/transaction"
)

func TestRegistrySeparatesWireAndMergedLookup(t *testing.T) {
	firstKey := registryServerKey(t, "first")
	middleKey := registryServerKey(t, "middle")
	lastKey := registryServerKey(t, "last")
	taggedKey := registryServerKey(t, "tagged")
	merge := transaction.MergeKey{CallID: "call@example.test", FromTag: "local", Method: "OPTIONS", CSeq: 42}
	otherMerge := merge
	otherMerge.CSeq++
	first, middle, last, tagged := new(int), new(int), new(int), new(int)
	var registry transaction.Registry[*int]

	if registry.Find(firstKey) != nil || len(registry.Related(merge)) != 0 ||
		registry.Len() != 0 || registry.Bytes() != 0 {
		t.Fatal("zero registry contains live transactions or bytes")
	}
	for _, entry := range []struct {
		key        transaction.Key
		merge      transaction.MergeKey
		record     *int
		generation uint64
	}{
		{firstKey, merge, first, 1},
		{middleKey, merge, middle, 2},
		{lastKey, merge, last, 3},
		{taggedKey, transaction.MergeKey{}, tagged, 4},
	} {
		if got := registry.Insert(entry.key, entry.merge, entry.record, 10); got != entry.generation {
			t.Fatalf("generation %d, want %d", got, entry.generation)
		}
		if registry.Find(entry.key) != entry.record {
			t.Fatalf("wire lookup for %v missed its live record", entry.key)
		}
	}
	if got := registry.Related(merge); !slices.Equal(got, []*int{first, middle, last}) {
		t.Fatalf("merged membership %v, want the three related records in insertion order", got)
	}
	if len(registry.Related(otherMerge)) != 0 || len(registry.Related(transaction.MergeKey{})) != 0 {
		t.Fatal("unrelated sequence or unindexed transaction appeared in merged lookup")
	}

	if registry.Remove(middleKey, merge, first, 10) {
		t.Fatal("removal succeeded with the wrong record")
	}
	if registry.Find(middleKey) != middle || registry.Len() != 4 || registry.Bytes() != 40 {
		t.Fatalf("wrong-record removal changed membership or accounting, len %d, bytes %d", registry.Len(), registry.Bytes())
	}
	if !registry.Remove(middleKey, merge, middle, 10) || registry.Find(middleKey) != nil {
		t.Fatal("removed wire key remains in lookup")
	}
	if got := registry.Related(merge); !slices.Equal(got, []*int{first, last}) {
		t.Fatalf("merged membership after removal %v, want the original first and last records", got)
	}
	if registry.Remove(middleKey, merge, middle, 10) || registry.Len() != 3 || registry.Bytes() != 30 {
		t.Fatalf("repeat removal changed accounting, len %d, bytes %d", registry.Len(), registry.Bytes())
	}
}

func TestRegistryCanRetireEveryLiveRecordDuringIteration(t *testing.T) {
	merge := transaction.MergeKey{CallID: "shutdown@example.test", FromTag: "caller", Method: "OPTIONS", CSeq: 3}
	firstKey := registryServerKey(t, "first")
	secondKey := registryServerKey(t, "second")
	first, second := new(int), new(int)
	var registry transaction.Registry[*int]
	registry.Insert(firstKey, merge, first, 23)
	registry.Insert(secondKey, merge, second, 11)
	registry.Charge(17)
	if got := registry.Bytes(); got != 51 {
		t.Fatalf("bytes after additional charge %d, want 51", got)
	}

	var retired int
	for record := range registry.Entries() {
		var removed bool
		switch record {
		case first:
			removed = registry.Remove(firstKey, merge, record, 23)
		case second:
			removed = registry.Remove(secondKey, merge, record, 11)
		default:
			t.Fatal("iteration returned a record outside the registry")
		}
		if !removed {
			t.Fatal("iteration returned a record that was already retired")
		}
		retired++
	}
	if retired != 2 || registry.Len() != 0 || registry.Find(firstKey) != nil ||
		registry.Find(secondKey) != nil || len(registry.Related(merge)) != 0 {
		t.Fatalf("retired %d records and left %d live, want two retired and zero live", retired, registry.Len())
	}
	if got := registry.Bytes(); got != 17 {
		t.Fatalf("bytes after removing live records %d, want the extra charge of 17", got)
	}
	registry.Charge(-17)
	if got := registry.Bytes(); got != 0 {
		t.Fatalf("bytes after releasing the extra charge %d, want 0", got)
	}
	if got := registry.Insert(firstKey, merge, first, 23); got != 3 {
		t.Fatalf("generation after draining registry %d, want 3", got)
	}
}

func registryServerKey(t *testing.T, branch string) transaction.Key {
	t.Helper()
	via := policyVia(t, "SIP/2.0/UDP peer.example.test;branch=z9hG4bK-"+branch)
	key, _, err := transaction.DeriveKey(via, transaction.ServerRole, policyMethod(t, "OPTIONS"))
	if err != nil {
		t.Fatal(err)
	}
	return key
}
