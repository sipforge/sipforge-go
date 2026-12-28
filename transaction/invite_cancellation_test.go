package transaction_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/transaction"
)

func TestInviteCancellationClaimsTagAndSchedulesOneFailure(t *testing.T) {
	var cancel transaction.InviteCancellation
	if !cancel.CanReserve() || cancel.Reserved() || cancel.Schedule(true) || cancel.CompleteSend() {
		t.Fatal("fresh cancellation state has unexpected work or reservations")
	}
	cancel.Reserve()
	if cancel.CanReserve() || !cancel.Reserved() || cancel.Schedule(true) {
		t.Fatal("reservation did not exclude a second claimant or prematurely admitted work")
	}
	if err := cancel.ClaimWire("outdated", "selected"); !errors.Is(err, transaction.ErrInvalid) {
		t.Fatalf("outdated CANCEL tag = %v, want invalid transaction", err)
	}
	if err := cancel.ValidateResponseTag("new", "selected"); err != nil {
		t.Fatalf("failed wire claim pinned the original response tag: %v", err)
	}
	if err := cancel.ClaimWire("selected", "selected"); err != nil {
		t.Fatal(err)
	}
	if err := cancel.ValidateResponseTag("other", "selected"); !errors.Is(err, transaction.ErrInvalid) {
		t.Fatalf("conflicting INVITE response tag = %v, want invalid transaction", err)
	}
	if err := cancel.ValidateResponseTag("selected", "selected"); err != nil {
		t.Fatalf("consistent INVITE response tag refused: %v", err)
	}

	cancel.Accept()
	if cancel.Schedule(false) || !cancel.Schedule(true) || cancel.Schedule(true) {
		t.Fatal("accepted cancellation did not reserve exactly one ready action")
	}
	if cancel.ClaimSchedule(false) || !cancel.Schedule(true) || !cancel.ClaimSchedule(true) {
		t.Fatal("busy lane did not permit retry of the ready cancellation")
	}
	cancel.BeginSend()
	if cancel.Schedule(true) || !cancel.CompleteSend() || cancel.CompleteSend() || cancel.Reserved() || !cancel.CanReserve() {
		t.Fatal("cancellation send did not release its reservation exactly once")
	}
	if err := cancel.ValidateResponseTag("other", "selected"); err != nil {
		t.Fatalf("settled CANCEL still pinned its response tag: %v", err)
	}
}

func TestInviteCancellationResetAndExecutedGate(t *testing.T) {
	var cancel transaction.InviteCancellation
	cancel.Reserve()
	if err := cancel.ClaimWire("initial", "initial"); err != nil {
		t.Fatal(err)
	}
	cancel.ReleaseReservation()
	if !cancel.CanReserve() || cancel.Reserved() || cancel.ValidateResponseTag("other", "initial") != nil {
		t.Fatal("failed admission kept a reservation or its pinned tag")
	}
	cancel.Reserve()
	if err := cancel.ClaimWire("selected", "selected"); err != nil {
		t.Fatal(err)
	}
	cancel.Accept()
	cancel.MarkExecuted()
	cancel.Reset()
	if cancel.Reserved() || cancel.CanReserve() || cancel.Schedule(true) ||
		cancel.ValidateResponseTag("other", "selected") != nil {
		t.Fatal("reset retained pending work or allowed cancellation of an executed INVITE")
	}
}

func TestInviteCancelTagsChargeOnlyNewDistinctTags(t *testing.T) {
	const defaultTag = "template-tag"
	tags := transaction.InviteCancelTags{
		Response: "sent-tag",
		Selected: strings.Clone(defaultTag),
		Staged:   strings.Clone("sent-tag"),
		Prepared: "",
		Waiting:  "waiting-tag",
	}
	if got, charge := tags.Intern(defaultTag); got != tags || charge != len(tags.Response)+len(tags.Waiting) {
		t.Fatalf("interned tags = %+v, charge %d, want distinct non-default tag storage", got, charge)
	}
	if got, charge := (transaction.InviteCancelTags{}).Intern(defaultTag); got != (transaction.InviteCancelTags{}) || charge != 0 {
		t.Fatalf("empty tags = %+v, charge %d", got, charge)
	}
}
