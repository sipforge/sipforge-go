package dialog_test

import (
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReferSequencesKeepIncomingAndOutgoingEvidenceIndependent(t *testing.T) {
	var refer dialog.ReferSequences
	if refer.FirstIncomingIs(0) || refer.FirstSent() != 0 {
		t.Fatal("fresh dialog reported REFER evidence")
	}
	refer.RecordIncoming(0)
	refer.RecordIncoming(8)
	if !refer.FirstIncomingIs(0) || refer.FirstIncomingIs(8) || refer.FirstSent() != 0 {
		t.Fatal("received REFER history did not preserve the first zero CSeq")
	}

	refer.RecordSent(44)
	refer.RecordSent(47)
	if refer.FirstSent() != 44 {
		t.Fatalf("later send changed first outgoing REFER to %d", refer.FirstSent())
	}
	refer.RecordSent(41)
	if refer.FirstSent() != 41 || !refer.FirstIncomingIs(0) || refer.FirstIncomingIs(41) {
		t.Fatalf("outgoing confirmations did not keep their earliest CSeq independently, first %d", refer.FirstSent())
	}
}

func TestDialogActivityKeepsInviteAndForkFlagsIndependent(t *testing.T) {
	var activity dialog.Activity
	activity.EndInvite()
	if activity.FromInvite() || activity.InviteEnded() || activity.Sent() || activity.ForkClaimed() || activity.InitialURIReplacement() {
		t.Fatal("non-INVITE dialog acquired activity flags")
	}
	activity.BeginInvite()
	activity.MarkSent()
	activity.SetForkClaimed(true)
	activity.SetInitialURIReplacement(true)
	if !activity.FromInvite() || activity.InviteEnded() || !activity.Sent() || !activity.ForkClaimed() || !activity.InitialURIReplacement() {
		t.Fatal("INVITE activity did not report independent flags")
	}
	activity.EndInvite()
	activity.BeginInvite()
	activity.SetForkClaimed(false)
	activity.SetInitialURIReplacement(false)
	if !activity.FromInvite() || !activity.InviteEnded() || !activity.Sent() || activity.ForkClaimed() || activity.InitialURIReplacement() {
		t.Fatal("ending INVITE or resetting fork flags changed unrelated recorded activity")
	}
}

func TestDialogActivityAcceptsOnlyMatchingSuccessfulBYEResponse(t *testing.T) {
	key := dialog.Key{CallID: "activity@example.test", LocalTag: "local", RemoteTag: "remote"}
	for _, tc := range []struct {
		name      string
		origin    bool
		status    int
		recipient string
		sender    string
		callID    string
		ended     bool
	}{
		{name: "accepted BYE", origin: true, status: 200, recipient: "local", sender: "remote", callID: key.CallID, ended: true},
		{name: "last successful status", origin: true, status: 299, recipient: "local", sender: "remote", callID: key.CallID, ended: true},
		{name: "different method created dialog", status: 200, recipient: "local", sender: "remote", callID: key.CallID},
		{name: "reversed parties", origin: true, status: 200, recipient: "remote", sender: "local", callID: key.CallID},
		{name: "different remote fork", origin: true, status: 200, recipient: "local", sender: "peer-fork", callID: key.CallID},
		{name: "missing local tag", origin: true, status: 200, sender: "remote", callID: key.CallID},
		{name: "different Call-ID", origin: true, status: 200, recipient: "local", sender: "remote", callID: "other@example.test"},
		{name: "provisional", origin: true, status: 199, recipient: "local", sender: "remote", callID: key.CallID},
		{name: "failure", origin: true, status: 481, recipient: "local", sender: "remote", callID: key.CallID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var activity, unrelatedFork dialog.Activity
			unrelatedFork.BeginInvite()
			if tc.origin {
				activity.BeginInvite()
			}
			activity.MarkSent()
			out := activityBYEResponse(t, tc.status, tc.recipient, tc.sender, tc.callID)
			activity.AcceptBYEResponse(key, out)
			if activity.InviteEnded() != tc.ended || activity.FromInvite() != tc.origin || !activity.Sent() ||
				!unrelatedFork.FromInvite() || unrelatedFork.InviteEnded() {
				t.Fatalf("accepted BYE ended INVITE = %t, want %t with unrelated flags unaffected", activity.InviteEnded(), tc.ended)
			}
		})
	}
}

func activityBYEResponse(t *testing.T, status int, local, remote, id string) *sip.Message {
	t.Helper()
	to := "<sip:local@example.test>"
	if local != "" {
		to += ";tag=" + local
	}
	wire := fmt.Appendf(nil, "SIP/2.0 %d Fixture\r\nVia: SIP/2.0/UDP 192.0.2.1:5060;branch=z9hG4bK-activity\r\n"+
		"From: <sip:remote@example.test>;tag=%s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 7 BYE\r\nContent-Length: 0\r\n\r\n",
		status, remote, to, id)
	msg, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	return msg
}
