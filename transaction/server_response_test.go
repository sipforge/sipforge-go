package transaction_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

const responseIdentityVia = "SIP/2.0/UDP 192.0.2.1:5090;branch=z9hG4bK-transaction"

func TestServerResponseCallIDChecksOriginalTransactionIdentity(t *testing.T) {
	id := responseServerIdentity(t, "OPTIONS")
	for _, tc := range []struct {
		name, via, method string
		cseq              uint32
	}{
		{name: "branch", via: "SIP/2.0/UDP 192.0.2.1:5090;branch=z9hG4bK-changed", cseq: 87, method: "OPTIONS"},
		{name: "sent-by", via: "SIP/2.0/UDP 192.0.2.2:5090;branch=z9hG4bK-transaction", cseq: 87, method: "OPTIONS"},
		{name: "CSeq number", via: responseIdentityVia, cseq: 88, method: "OPTIONS"},
		{name: "CSeq method", via: responseIdentityVia, cseq: 87, method: "BYE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := parseResponseIdentityMessage(t, responseIdentityFixture(200, tc.via, tc.cseq, tc.method))
			if _, err := id.ServerResponseCallID(msg); !errors.Is(err, transaction.ErrInvalid) {
				t.Fatalf("changed %s response validation = %v", tc.name, err)
			}
		})
	}

	wire := responseIdentityFixture(200, responseIdentityVia, 87, "OPTIONS")
	msg := parseResponseIdentityMessage(t, wire)
	owned, err := id.ServerResponseCallID(msg)
	clear(wire)
	if err != nil || owned != "response-id@example.test" {
		t.Fatalf("validated Call-ID = (%q, %v)", owned, err)
	}

	request := responseIdentityRequest(t, "OPTIONS")
	client, _, err := transaction.ClientIdentity(request, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	msg = parseResponseIdentityMessage(t, responseIdentityFixture(200, responseIdentityVia, 87, "OPTIONS"))
	if _, err := client.ServerResponseCallID(msg); !errors.Is(err, transaction.ErrInvalid) {
		t.Fatalf("response validated against client identity: %v", err)
	}
	if _, err := id.ServerResponseCallID(request); !errors.Is(err, transaction.ErrInvalid) {
		t.Fatalf("request validated as a response: %v", err)
	}
}

func TestServerResponseCallIDMethodSpecificStatusRules(t *testing.T) {
	for _, tc := range []struct {
		method  string
		status  int
		allowed bool
	}{
		{method: "OPTIONS", status: 100, allowed: true},
		{method: "OPTIONS", status: 101},
		{method: "OPTIONS", status: 199},
		{method: "OPTIONS", status: 200, allowed: true},
		{method: "OPTIONS", status: 401, allowed: true},
		{method: "OPTIONS", status: 407, allowed: true},
		{method: "OPTIONS", status: 408},
		{method: "OPTIONS", status: 699, allowed: true},
		{method: "CANCEL", status: 200, allowed: true},
		{method: "CANCEL", status: 401},
		{method: "CANCEL", status: 407},
		{method: "CANCEL", status: 481, allowed: true},
		{method: "INVITE", status: 180, allowed: true},
		{method: "INVITE", status: 408, allowed: true},
		{method: "SUBSCRIBE", status: 200, allowed: true},
		{method: "SUBSCRIBE", status: 202},
		{method: "NOTIFY", status: 202},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.method, tc.status), func(t *testing.T) {
			id := responseServerIdentity(t, tc.method)
			msg := parseResponseIdentityMessage(t, responseIdentityFixture(tc.status, responseIdentityVia, 87, tc.method))
			owned, err := id.ServerResponseCallID(msg)
			if tc.allowed {
				if err != nil || owned != "response-id@example.test" {
					t.Fatalf("allowed response validation = (%q, %v)", owned, err)
				}
			} else if !errors.Is(err, transaction.ErrInvalid) {
				t.Fatalf("invalid response validation = (%q, %v)", owned, err)
			}
		})
	}
}

func TestCanSendInviteResponseFollowsPhaseAndRetentionDeadline(t *testing.T) {
	expiry := time.Unix(100, 0)
	before := expiry.Add(-time.Nanosecond)
	for _, tc := range []struct {
		name    string
		state   transaction.State
		status  int
		now     time.Time
		allowed bool
	}{
		{name: "provisional while trying", state: transaction.Trying, status: 180, now: before, allowed: true},
		{name: "failure while proceeding", state: transaction.Proceeding, status: 486, now: before, allowed: true},
		{name: "success retry before expiry", state: transaction.Accepted, status: 200, now: before, allowed: true},
		{name: "upper success boundary", state: transaction.Accepted, status: 299, now: before, allowed: true},
		{name: "retry at expiry", state: transaction.Accepted, status: 200, now: expiry},
		{name: "retry after expiry", state: transaction.Accepted, status: 200, now: expiry.Add(time.Nanosecond)},
		{name: "provisional after acceptance", state: transaction.Accepted, status: 199, now: before},
		{name: "failure after acceptance", state: transaction.Accepted, status: 300, now: before},
		{name: "already completed", state: transaction.Completed, status: 200, now: before},
		{name: "not yet started", state: transaction.Null, status: 100, now: before},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := transaction.CanSendInviteResponse(tc.state, tc.status, tc.now, expiry); got != tc.allowed {
				t.Fatalf("can send INVITE response = %t, want %t", got, tc.allowed)
			}
		})
	}
}

func TestCanQueueInviteResponseSerializesActiveWritesAndCancel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		state   transaction.State
		queue   transaction.InviteResponseQueue
		allowed bool
	}{
		{name: "idle writer", state: transaction.Proceeding, allowed: true},
		{name: "automatic response", state: transaction.Trying, queue: transaction.InviteResponseQueue{Active: true, Automatic: true}, allowed: true},
		{name: "published provisional", state: transaction.Proceeding, queue: transaction.InviteResponseQueue{Active: true, Published: true, ActiveStatus: 183}, allowed: true},
		{name: "unpublished provisional", state: transaction.Proceeding, queue: transaction.InviteResponseQueue{Active: true, ActiveStatus: 183}},
		{name: "published 100 excluded", state: transaction.Proceeding, queue: transaction.InviteResponseQueue{Active: true, Published: true, ActiveStatus: 100}},
		{name: "accepted active success", state: transaction.Accepted, queue: transaction.InviteResponseQueue{Active: true, ActiveStatus: 200}, allowed: true},
		{name: "accepted active earlier provisional", state: transaction.Accepted, queue: transaction.InviteResponseQueue{Active: true, ActiveStatus: 180}},
		{name: "success in admission", state: transaction.Proceeding, queue: transaction.InviteResponseQueue{Active: true, ActiveStatus: 200}},
		{name: "waiting slot held", state: transaction.Accepted, queue: transaction.InviteResponseQueue{Waiting: true}},
		{name: "CANCEL reservation held", state: transaction.Proceeding, queue: transaction.InviteResponseQueue{Active: true, Automatic: true, CancelReserved: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := transaction.CanQueueInviteResponse(tc.state, tc.queue); got != tc.allowed {
				t.Fatalf("can queue INVITE response = %t, want %t", got, tc.allowed)
			}
		})
	}
}

func TestNonInviteResponseAndDuplicateReplayAdmission(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		state                              transaction.State
		saved, unreliable, responsePending bool
		sendNew, replay, wait              bool
	}{
		{name: "null", state: transaction.Null},
		{name: "first response", state: transaction.Trying, sendNew: true},
		{name: "proceeding before replay saved", state: transaction.Proceeding, sendNew: true},
		{name: "reliable pending write", state: transaction.Proceeding, saved: true, responsePending: true, sendNew: true, wait: true},
		{name: "datagram replay behind pending write", state: transaction.Proceeding, saved: true, unreliable: true, responsePending: true, sendNew: true, replay: true},
		{name: "reliable completed replay", state: transaction.Completed, saved: true, replay: true},
		{name: "retired even with saved wire", state: transaction.Terminated, saved: true, unreliable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := transaction.CanSendNonInviteResponse(tc.state); got != tc.sendNew {
				t.Fatalf("new ordinary response eligible = %t, want %t", got, tc.sendNew)
			}
			replay, wait := transaction.ReplayNonInviteDuplicate(tc.state, tc.saved, tc.unreliable, tc.responsePending)
			if replay != tc.replay || wait != tc.wait {
				t.Fatalf("duplicate handling = (replay %t, wait %t), want (replay %t, wait %t)", replay, wait, tc.replay, tc.wait)
			}
		})
	}
}

func responseServerIdentity(t *testing.T, method string) transaction.Identity {
	t.Helper()
	id, err := transaction.ServerIdentity(responseIdentityRequest(t, method), method == "INVITE")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func responseIdentityRequest(t *testing.T, method string) *sip.Message {
	t.Helper()
	return parseResponseIdentityMessage(t, fmt.Appendf(nil, "%s sip:server.example.test SIP/2.0\r\nVia: %s\r\n"+
		"From: <sip:client@example.test>;tag=client\r\nTo: <sip:server@example.test>\r\n"+
		"Call-ID: request-id@example.test\r\nCSeq: 87 %s\r\nContent-Length: 0\r\n\r\n", method, responseIdentityVia, method))
}

func responseIdentityFixture(status int, via string, cseq uint32, method string) []byte {
	return fmt.Appendf(nil, "SIP/2.0 %d Fixture\r\nVia: %s\r\n"+
		"From: <sip:client@example.test>;tag=client\r\nTo: <sip:server@example.test>;tag=server\r\n"+
		"Call-ID: response-id@example.test\r\nCSeq: %d %s\r\nContent-Length: 0\r\n\r\n", status, via, cseq, method)
}

func parseResponseIdentityMessage(t *testing.T, wire []byte) *sip.Message {
	t.Helper()
	msg, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	return msg
}
