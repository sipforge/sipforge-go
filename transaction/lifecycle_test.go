package transaction_test

import (
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/transaction"
)

func TestLaneRetirementPreemptsDeferredProtocolWork(t *testing.T) {
	var lane transaction.Lane
	if lane.Active() {
		t.Fatal("zero lane is active")
	}
	lane.Claim()
	if !lane.Active() {
		t.Fatal("claimed lane is idle")
	}
	lane.DeferTimer()
	lane.Enqueue(transaction.Action{Run: func() { t.Fatal("pending action ran during retirement selection") }})
	want := transaction.Retirement{Kind: transaction.LocalTermination, Status: 487}
	lane.DeferRetirement(want)
	if got := lane.PendingRetirement(); got != want {
		t.Fatalf("pending retirement %+v, want %+v", got, want)
	}
	got, timer, run := lane.Next(false)
	if got != want || timer || run != nil {
		t.Fatalf("selected retirement %+v, timer %v, action %v", got, timer, run != nil)
	}
	if lane.Retiring() || !lane.TimerDue() || len(lane.TakeActions()) != 1 {
		t.Fatal("selecting retirement also consumed unrelated pending work")
	}
	lane.Release()
	if lane.Active() {
		t.Fatal("released lane remains active")
	}
}

func TestLaneUnansweredRetirementWaitsForFinalWrite(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer bool
	}{
		{name: "final write answers request", answer: true},
		{name: "request remains unanswered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			phase := transaction.Phase{State: transaction.Trying}
			var lane transaction.Lane
			lane.Claim()
			lane.DeferTimer()
			request := transaction.Retirement{Kind: transaction.TimerTermination, Status: 408, Unanswered: true}
			lane.DeferRetirement(request)
			var writes []int
			lane.Enqueue(transaction.Action{Run: func() { writes = append(writes, 100) }})
			lane.Enqueue(transaction.Action{Run: func() {
				writes = append(writes, 200)
				if tc.answer {
					phase.Transition(transaction.Completed, 200)
				}
			}})

			retirement, timer, run := lane.Next(phase.Unanswered())
			if retirement != (transaction.Retirement{}) || !timer || run != nil || lane.TimerDue() {
				t.Fatalf("selected retirement %+v, timer %v, action %v for deferred expiry", retirement, timer, run != nil)
			}
			for index, status := range []int{100, 200} {
				retirement, timer, run := lane.Next(phase.Unanswered())
				if retirement != (transaction.Retirement{}) || timer || run == nil {
					t.Fatalf("selected retirement %+v, timer %v, action %v before write %d", retirement, timer, run != nil, status)
				}
				if !lane.Retiring() {
					t.Fatalf("conditional retirement disappeared before write %d", status)
				}
				run()
				if len(writes) != index+1 || writes[index] != status {
					t.Fatalf("writes %v after selecting write %d", writes, status)
				}
			}

			want := request
			if tc.answer {
				want = transaction.Retirement{}
			}
			retirement, timer, run = lane.Next(phase.Unanswered())
			if retirement != want || timer || run != nil || lane.Retiring() {
				t.Fatalf("selected retirement %+v, want %+v, timer %v, action %v", retirement, want, timer, run != nil)
			}
			retirement, timer, run = lane.Next(phase.Unanswered())
			if retirement != (transaction.Retirement{}) || timer || run != nil {
				t.Fatal("resolved retirement or expired timer was selected again")
			}
		})
	}
}

func TestLaneTimerResetAndActionDisposal(t *testing.T) {
	var lane transaction.Lane
	lane.Claim()
	stale := lane.ResetTimer()
	lane.DeferTimer()
	var discarded []int
	for _, id := range []int{1, 2} {
		lane.Enqueue(transaction.Action{
			Run:     func() { t.Fatalf("withdrawn action %d ran", id) },
			Discard: func() { discarded = append(discarded, id) },
		})
	}
	current := lane.ResetTimer()
	if current == stale || lane.Generation() != current || lane.TimerDue() {
		t.Fatalf("reset kept the stale occurrence, generation %d after %d, timer due %v", current, stale, lane.TimerDue())
	}
	actions := lane.TakeActions()
	if len(actions) != 2 || len(discarded) != 0 {
		t.Fatalf("detached %d actions and automatically discarded %d", len(actions), len(discarded))
	}
	retirement, timer, run := lane.Next(true)
	if retirement != (transaction.Retirement{}) || timer || run != nil || len(lane.TakeActions()) != 0 {
		t.Fatal("obsolete expiry or withdrawn action remains selectable")
	}
	for _, action := range actions {
		action.Discard()
	}
	if !slices.Equal(discarded, []int{1, 2}) {
		t.Fatalf("discarded %v, want each withdrawn action in admission order", discarded)
	}
	lane.DeferTimer()
	retirement, timer, run = lane.Next(true)
	if retirement != (transaction.Retirement{}) || !timer || run != nil || lane.TimerDue() {
		t.Fatal("new timer did not produce exactly one selection")
	}
}
