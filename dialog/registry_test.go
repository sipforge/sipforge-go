package dialog_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func TestRegistryIndexesEarlyBranchesAndRejectsAtomicReplacement(t *testing.T) {
	const maxBytes = 256
	seed := registryInfo(t, dialog.Key{CallID: "fork@example.test", LocalTag: "local"}, dialog.Initial)
	first, fork, duplicate := new(dialog.Branch), new(dialog.Branch), new(dialog.Branch)
	var registry dialog.Registry[*dialog.Branch]
	if _, err := registry.Admit(first, first, seed, 7, 3, maxBytes); err != nil {
		t.Fatal(err)
	}
	if registry.Find(seed.Key) != nil || first.Info.Key != seed.Key {
		t.Fatal("an incomplete seed must be retained without exact lookup")
	}

	early := seed
	early.State, early.Key.RemoteTag = dialog.Early, "Remote-A"
	early.NextLocalCSeq, early.RemoteCSeq, early.HasRemoteCSeq = 44, 13, true
	if err := registry.Replace(first, first, early, maxBytes); err != nil {
		t.Fatal(err)
	}
	other := early
	other.Key.RemoteTag = "Remote-B"
	other.Target = registryTarget(t, "sip:fork@other.example.test")
	if _, err := registry.Admit(fork, fork, other, 0, 3, maxBytes); err != nil {
		t.Fatal(err)
	}
	folded := early.Key
	folded.RemoteTag = "remote-a"
	if registry.Find(early.Key) != first || registry.Find(other.Key) != fork ||
		registry.Find(seed.Key) != nil || registry.Find(folded) != nil ||
		fork.Info.Target == first.Info.Target {
		t.Fatal("early forks are missing, share a target or admit an inexact lookup")
	}

	confirmed := early
	confirmed.State = dialog.Confirmed
	confirmed.Target = registryTarget(t, "sip:redirect@edge.example.test")
	previousBytes := registry.Bytes()
	if _, err := registry.Admit(duplicate, duplicate, early, 1, 3, maxBytes); !errors.Is(err, dialog.ErrInvalid) {
		t.Fatalf("duplicate admission error %v, want invalid identity", err)
	}
	if duplicate.Info.Key != (dialog.Key{}) || registry.Bytes() != previousBytes {
		t.Fatal("rejected admission changed destination branch or retained charges")
	}
	if _, err := registry.Admit(duplicate, duplicate, seed, 0, 3, maxBytes); err != nil {
		t.Fatal(err)
	}
	previousBytes = registry.Bytes()
	if err := registry.Replace(duplicate, duplicate, early, maxBytes); !errors.Is(err, dialog.ErrInvalid) {
		t.Fatalf("establishing a seed on a live identity returned %v, want invalid identity", err)
	}
	if duplicate.Info.Key != seed.Key || duplicate.Info.State != dialog.Initial ||
		registry.Find(early.Key) != first || registry.Find(seed.Key) != nil || registry.Bytes() != previousBytes {
		t.Fatal("rejected branch establishment published a duplicate identity or changed the seed")
	}
	for _, tc := range []struct {
		name   string
		mutate func(*dialog.Info)
		want   error
	}{
		{"new Call-ID", func(info *dialog.Info) { info.Key.CallID = "changed" }, dialog.ErrInvalid},
		{"new local tag", func(info *dialog.Info) { info.Key.LocalTag = "changed" }, dialog.ErrInvalid},
		{"other fork's remote tag", func(info *dialog.Info) { info.Key.RemoteTag = other.Key.RemoteTag }, dialog.ErrInvalid},
		{"reversed role", func(info *dialog.Info) { info.Role = transaction.ServerRole }, dialog.ErrInvalid},
		{"oversized target", func(info *dialog.Info) {
			info.Target = registryTarget(t, "sip:"+strings.Repeat("x", maxBytes)+"@example.test")
		}, dialog.ErrCapacity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := confirmed
			tc.mutate(&candidate)
			if err := registry.Replace(first, first, candidate, maxBytes); !errors.Is(err, tc.want) {
				t.Fatalf("replace error %v, want %v", err, tc.want)
			}
			if registry.Bytes() != previousBytes || registry.Find(early.Key) != first ||
				registry.Find(other.Key) != fork || first.Info.Key != early.Key ||
				first.Info.Role != early.Role || first.Info.State != dialog.Early || first.Info.Target != early.Target {
				t.Fatal("rejected replacement changed the index, branch or byte charge")
			}
		})
	}

	if err := registry.Replace(first, first, confirmed, maxBytes); err != nil {
		t.Fatal(err)
	}
	if registry.Find(early.Key) != first || first.Info.State != dialog.Confirmed ||
		first.Info.Target != confirmed.Target || first.Info.NextLocalCSeq != 44 ||
		first.Info.RemoteCSeq != 13 || !first.Info.HasRemoteCSeq || fork.Info.State != dialog.Early {
		t.Fatal("confirmation failed to update only the selected branch and retain its sequences")
	}
}

type registryReplacesRecord struct {
	branch  dialog.Branch
	retired bool
}

func TestRegistryReplacesCanSeeOnlyUniquelyMatchedRetainedBranches(t *testing.T) {
	firstKey := dialog.Key{CallID: "Exact@Example.test", LocalTag: "Local", RemoteTag: "Remote"}
	foldedKey := dialog.Key{CallID: firstKey.CallID, LocalTag: "LOCAL", RemoteTag: "REMOTE"}
	first, folded := new(registryReplacesRecord), new(registryReplacesRecord)
	var registry dialog.Registry[*registryReplacesRecord]
	if _, err := registry.Admit(first, &first.branch, registryInfo(t, firstKey, dialog.Confirmed), 0, 2, 256); err != nil {
		t.Fatal(err)
	}
	value := sip.ReplacesValue{CallID: []byte(firstKey.CallID), ToTag: []byte("loCAL"), FromTag: []byte("reMOTE")}
	retained := func(record *registryReplacesRecord) bool { return !record.retired }
	if got := registry.ReplacesMatch(value, retained); got != first {
		t.Fatal("Replaces missed the matching Call-ID and case-folded tags")
	}
	mismatched := value
	mismatched.CallID = []byte(strings.ToLower(firstKey.CallID))
	if got := registry.ReplacesMatch(mismatched, retained); got != nil {
		t.Fatal("Replaces folded the Call-ID")
	}

	charge := registry.Bytes()
	registry.Terminate(first, &first.branch, true)
	if registry.Find(firstKey) != nil || first.branch.Info.State != dialog.Terminated ||
		registry.Bytes() != charge || registry.ReplacesMatch(value, retained) != first {
		t.Fatal("termination did not preserve the retained replacement identity and charge")
	}
	if _, err := registry.Admit(folded, &folded.branch, registryInfo(t, foldedKey, dialog.Confirmed), 0, 2, 256); err != nil {
		t.Fatal(err)
	}
	if registry.Find(foldedKey) != folded || registry.ReplacesMatch(value, retained) != nil {
		t.Fatal("ambiguity between retained and live branches selected a replacement")
	}
	first.retired = true
	if registry.ReplacesMatch(value, retained) != folded {
		t.Fatal("a retired resource awaiting registry cleanup masked the live match")
	}
	registry.Release(first, &first.branch)
	registry.Terminate(folded, &folded.branch, false)
	if registry.ReplacesMatch(value, retained) != nil {
		t.Fatal("termination without retention left a replacement candidate")
	}
	registry.Release(folded, &folded.branch)
	if registry.Bytes() != 0 || registry.Len() != 0 || registry.Find(foldedKey) != nil {
		t.Fatal("final releases left state in the registry")
	}
}

func TestRegistryAccountsForExtraStorageAndRetainedRecordLimit(t *testing.T) {
	key := dialog.Key{CallID: "limits", LocalTag: "local", RemoteTag: "remote"}
	info := registryInfo(t, key, dialog.Confirmed)
	var registry dialog.Registry[*dialog.Branch]
	branch, next := new(dialog.Branch), new(dialog.Branch)
	const maxRecords, maxBytes = 1, 256
	if _, err := registry.Admit(branch, branch, info, 3, maxRecords, maxBytes); err != nil {
		t.Fatal(err)
	}
	base := registry.Bytes()
	const additional = 9
	limit := base + additional
	if err := registry.ChangeExtra(branch, additional, limit); err != nil || registry.Bytes() != limit {
		t.Fatalf("charge at the exact limit returned %v, total %d, want %d", err, registry.Bytes(), limit)
	}
	if err := registry.ChangeExtra(branch, 1, limit); !errors.Is(err, dialog.ErrCapacity) || registry.Bytes() != limit {
		t.Fatalf("charge beyond the limit returned %v, total %d, want capacity error and %d", err, registry.Bytes(), limit)
	}
	if err := registry.ChangeExtra(branch, -additional, limit); err != nil || registry.Bytes() != base {
		t.Fatalf("releasing extra charge returned %v, total %d, want %d", err, registry.Bytes(), base)
	}

	registry.Terminate(branch, branch, true)
	candidate := info
	candidate.Key.RemoteTag = "fork"
	if _, err := registry.Admit(next, next, candidate, 0, maxRecords, maxBytes); !errors.Is(err, dialog.ErrCapacity) {
		t.Fatalf("terminated but retained branch did not count against the record limit, error %v", err)
	}
	if next.Info.Key != (dialog.Key{}) || registry.Bytes() != base {
		t.Fatal("failed admission consumed retained bytes or changed the branch")
	}
	registry.Release(branch, branch)
	if _, err := registry.Admit(next, next, candidate, 0, maxRecords, maxBytes); err != nil {
		t.Fatalf("final release did not free the record slot, error %v", err)
	}
	registry.Release(next, next)
	if registry.Bytes() != 0 || registry.Find(candidate.Key) != nil {
		t.Fatal("releasing the last branch did not clear the index and charge")
	}
}

func registryInfo(t *testing.T, key dialog.Key, state dialog.State) dialog.Info {
	t.Helper()
	return dialog.Info{
		Key: key, State: state, Role: transaction.ClientRole,
		Target: registryTarget(t, "sip:callee@example.test"),
	}
}

func registryTarget(t *testing.T, uri string) *sip.URI {
	t.Helper()
	target, err := sip.ParseURI([]byte(uri), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return target
}
