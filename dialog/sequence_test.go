package dialog_test

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/transaction"
)

func TestSequencesAdvanceLocalOnlyOnCommit(t *testing.T) {
	var sequences dialog.Sequences
	var info dialog.Info
	unavailable := errors.New("generation unavailable")
	if _, err := sequences.Reserve(info, func() (uint32, error) { return 0, unavailable }); !errors.Is(err, unavailable) {
		t.Fatalf("reserve with failed generation returned %v", err)
	}
	generate := func() (uint32, error) { return 42, nil }
	first, err := sequences.Local(info, generate)
	if err != nil || first != 42 || info.NextLocalCSeq != 0 {
		t.Fatalf("prepare returned %d, %v with next local CSeq %d", first, err, info.NextLocalCSeq)
	}
	reserved, err := sequences.Reserve(info, nil)
	if err != nil || reserved != first || info.NextLocalCSeq != 0 {
		t.Fatalf("reserve returned %d, %v with next local CSeq %d", reserved, err, info.NextLocalCSeq)
	}
	if _, err := sequences.Reserve(info, nil); !errors.Is(err, dialog.ErrState) {
		t.Fatalf("duplicate reservation returned %v, want invalid state", err)
	}

	sequences.Release()
	retry, err := sequences.Reserve(info, nil)
	if err != nil || retry != first || info.NextLocalCSeq != 0 {
		t.Fatalf("retry after rollback returned %d, %v with next local CSeq %d", retry, err, info.NextLocalCSeq)
	}
	sequences.Commit(&info, retry)
	next, err := sequences.Reserve(info, nil)
	if err != nil || next != first+1 || info.NextLocalCSeq != next {
		t.Fatalf("reserve after commit returned %d, %v with next local CSeq %d", next, err, info.NextLocalCSeq)
	}
}

func TestBranchRemoteSequencePreservesHighestValue(t *testing.T) {
	branch := dialog.Branch{Info: dialog.Info{NextLocalCSeq: 37}}
	for _, step := range []struct{ received, want uint32 }{
		{0, 0}, {8, 8}, {8, 8}, {7, 8}, {12, 12}, {9, 12},
	} {
		branch.AdvanceRemote(step.received)
		if !branch.Info.HasRemoteCSeq || branch.Info.RemoteCSeq != step.want || branch.Info.NextLocalCSeq != 37 {
			t.Fatalf("after remote CSeq %d got %+v, want remote CSeq %d and local CSeq 37", step.received, branch.Info, step.want)
		}
	}
}

func TestSequencesKeepIndependentTargetRefreshEvidence(t *testing.T) {
	var sequences dialog.Sequences
	client := sequences.Target(transaction.ClientRole)
	server := sequences.Target(transaction.ServerRole)
	if client.Recorded() || server.Recorded() || sequences.RefreshedTarget() || !client.Allows(42, 17) {
		t.Fatal("empty refresh history rejected the first proposal or reported prior evidence")
	}
	client.Record(42, 17, true)
	for _, step := range []struct {
		sequence   uint32
		generation uint64
		want       bool
	}{
		{41, 17, false},
		{42, 0, false},
		{42, 18, false},
		{42, 17, true},
		{43, 18, true},
	} {
		if got := client.Allows(step.sequence, step.generation); got != step.want {
			t.Fatalf("CSeq %d in generation %d allowed %v, want %v", step.sequence, step.generation, got, step.want)
		}
	}
	if !client.Recorded() || server.Recorded() || !server.Allows(12, 5) || !sequences.RefreshedTarget() {
		t.Fatal("client evidence changed server history or left the target unrecorded")
	}
	server.Record(12, 5, false)
	client.Record(43, 18, false)
	if !sequences.RefreshedTarget() || client.Allows(42, 17) ||
		!server.Recorded() || !server.Allows(12, 5) || server.Allows(12, 18) {
		t.Fatal("Contact-only evidence erased a committed remote target or shared refresh history")
	}

	var contactOnly dialog.Sequences
	contactOnly.Target(transaction.ServerRole).Record(12, 5, false)
	if contactOnly.RefreshedTarget() {
		t.Fatal("a Contact-only refresh reported a remote target")
	}
}
