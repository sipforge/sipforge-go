package transaction_test

import (
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go/transaction"
)

func TestClassifyInviteReplyBoundariesAndRetention(t *testing.T) {
	statuses := []int{99, 100, 199, 200, 299, 300, 699, 700}
	for _, tc := range []struct {
		name     string
		state    transaction.State
		awaiting bool
		retained bool
		replies  []transaction.InviteReply
	}{
		{
			name: "calling", state: transaction.Calling, awaiting: true,
			replies: []transaction.InviteReply{transaction.InviteReplyIgnore, transaction.InviteReplyProvisional, transaction.InviteReplyProvisional, transaction.InviteReplySuccess, transaction.InviteReplySuccess, transaction.InviteReplyFailure, transaction.InviteReplyFailure, transaction.InviteReplyIgnore},
		},
		{
			name: "proceeding", state: transaction.Proceeding, awaiting: true,
			replies: []transaction.InviteReply{transaction.InviteReplyIgnore, transaction.InviteReplyProvisional, transaction.InviteReplyProvisional, transaction.InviteReplySuccess, transaction.InviteReplySuccess, transaction.InviteReplyFailure, transaction.InviteReplyFailure, transaction.InviteReplyIgnore},
		},
		{
			name: "accepted", state: transaction.Accepted, retained: true,
			replies: []transaction.InviteReply{transaction.InviteReplyRetainedIgnore, transaction.InviteReplyRetainedIgnore, transaction.InviteReplyRetainedIgnore, transaction.InviteReplySuccessReplay, transaction.InviteReplySuccessReplay, transaction.InviteReplyRetainedIgnore, transaction.InviteReplyRetainedIgnore, transaction.InviteReplyRetainedIgnore},
		},
		{
			name: "completed", state: transaction.Completed, retained: true,
			replies: []transaction.InviteReply{transaction.InviteReplyRetainedIgnore, transaction.InviteReplyRetainedIgnore, transaction.InviteReplyRetainedIgnore, transaction.InviteReplyRetainedIgnore, transaction.InviteReplyRetainedIgnore, transaction.InviteReplyFailureReplay, transaction.InviteReplyFailureReplay, transaction.InviteReplyRetainedIgnore},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := transaction.Phase{State: tc.state}
			if got := p.AwaitingClientResponse(); got != tc.awaiting {
				t.Fatalf("awaiting response = %t, want %t", got, tc.awaiting)
			}
			for i, status := range statuses {
				want := tc.replies[i]
				wantMatch := want != transaction.InviteReplyIgnore && want != transaction.InviteReplyRetainedIgnore
				if got := transaction.ClassifyInviteReply(tc.state, status); got != want || got.Match() != wantMatch || got.Retained() != tc.retained {
					t.Errorf("status %d classified %v (match %t, retained %t), want %v (match %t, retained %t)",
						status, got, got.Match(), got.Retained(), want, wantMatch, tc.retained)
				}
			}
		})
	}
	for _, state := range []transaction.State{transaction.Null, transaction.Trying, transaction.Confirmed, transaction.Terminated, transaction.Destroyed} {
		t.Run(fmt.Sprint(state), func(t *testing.T) {
			p := transaction.Phase{State: state}
			if got := transaction.ClassifyInviteReply(state, 200); got != transaction.InviteReplyIgnore || got.Match() || got.Retained() || p.AwaitingClientResponse() {
				t.Errorf("state %d unexpectedly awaits or matches an INVITE client response", state)
			}
		})
	}
}
