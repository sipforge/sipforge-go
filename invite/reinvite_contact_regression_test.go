package invite_test

import (
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func setReinviteContact(t *testing.T, message *sip.Message, value string) {
	t.Helper()
	row, _, err := sip.ParseHeaderValue([]byte("Contact"), []byte(value+"\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if index, _, ok := message.FindHeaderByType(sip.HeaderContact, 0); ok {
		err = message.ReplaceHeader(index, row)
	} else {
		err = message.AppendHeader(row)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestReinviteOutgoingContactPersistsOnlyAfterSuccess(t *testing.T) {
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 180 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{})
	original := sessionHeader(f.start, "Contact")
	rejected := "<sip:rejected@" + f.transport.LocalAddr().String() + ">"
	accepted := "<sip:accepted@" + f.transport.LocalAddr().String() + ">"
	sendContact := func(old, next string) *sip.Message {
		t.Helper()
		draft, err := f.session.PrepareReinvite(pionDescription(t, []byte(reinviteChangedOffer)))
		if err != nil {
			t.Fatal(err)
		}
		if contact := sessionHeader(draft.Message(), "Contact"); contact != old {
			draft.Release()
			t.Fatalf("prepared Contact = %q, want %q", contact, old)
		}
		setReinviteContact(t, draft.Message(), next)
		if err := f.session.SendReinvite(t.Context(), draft, invite.ReinviteOptions{}); err != nil {
			draft.Release()
			t.Fatal(err)
		}
		_, request := sessionUDPRequest(t, f.peer, sip.MethodInvite)
		if contact := sessionHeader(request, "Contact"); contact != next {
			t.Fatalf("wire Contact = %q, want %q", contact, next)
		}
		return request
	}

	first := sendContact(original, rejected)
	f.send(t, sessionResponse(first, 488, "Not Acceptable Here", "", "", ""))
	sessionUDPRequest(t, f.peer, sip.MethodAck)
	if event := sessionEvent(t, f.media); event.Err == nil {
		t.Fatalf("488 media outcome = %+v, want failure", event)
	}

	second := sendContact(original, accepted)
	f.send(t, sessionResponse(second, 200, "OK", "", "sip:callee@"+sessionPeerAddress(f.peer).String(), reinviteChangedAnswer))
	sessionUDPRequest(t, f.peer, sip.MethodAck)
	requireReinviteSuccessfulMedia(t, f.media)
	third := f.outgoing(t, nil, invite.ReinviteOptions{})
	if contact := sessionHeader(third, "Contact"); contact != accepted {
		t.Fatalf("following request Contact = %q, want accepted %q", contact, accepted)
	}
}

func TestReinviteResponseContactPersistsOnlyAfterSuccess(t *testing.T) {
	const rejectedSeq = sessionRequestSequence + 1
	const acceptedSeq = rejectedSeq + 1
	controls := make(chan invite.ReinviteEvent, 4)
	failureACK, successACK := make(chan struct{}, 1), make(chan struct{}, 1)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 180 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnReinvite: func(_ *invite.Session, event invite.ReinviteEvent) invite.ReinviteMode {
			controls <- event
			return invite.ReinviteManual
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if isReinviteAcceptedACK(tx, event, acceptedSeq) {
				successACK <- struct{}{}
			}
			if tx.Info().CSeq == rejectedSeq && tx.Info().Method.Kind() == sip.MethodInvite && event.State == sipforge.TransactionConfirmed {
				failureACK <- struct{}{}
			}
		},
	})
	original := "<sip:callee@" + f.transport.LocalAddr().String() + ">"
	rejected := "<sip:rejected@" + f.transport.LocalAddr().String() + ">"
	accepted := "<sip:accepted@" + f.transport.LocalAddr().String() + ">"
	sendContact := func(sequence int, branch string, status int, advertised string) {
		t.Helper()
		f.send(t, f.request("INVITE", branch, sequence, sdpField, []byte(reinviteChangedOffer)))
		if event := sessionEvent(t, controls); event.CSeq != uint32(sequence) {
			t.Fatalf("response control CSeq = %d, want %d", event.CSeq, sequence)
		}
		description := pionDescription(t, []byte(reinviteChangedAnswer))
		if status >= 300 {
			description = nil
		}
		out, err := f.session.PrepareReinviteResponse(status, "", description)
		if err != nil {
			t.Fatal(err)
		}
		setReinviteContact(t, out.Message(), advertised)
		if err := f.session.SendReinviteResponse(t.Context(), out); err != nil {
			out.Release()
			t.Fatal(err)
		}
		_, reply := f.response(t, sequence, status)
		if contact := sessionHeader(reply, "Contact"); contact != advertised {
			t.Fatalf("wire response Contact = %q, want %q", contact, advertised)
		}
		if status < 300 {
			branch += "-success-ack"
		}
		f.send(t, f.request("ACK", branch, sequence, "", nil))
	}

	sendContact(rejectedSeq, "rejected-contact", 488, rejected)
	sessionEvent(t, failureACK)
	draft, err := f.session.PrepareReinvite(nil)
	if err != nil {
		t.Fatal(err)
	}
	contact := sessionHeader(draft.Message(), "Contact")
	draft.Release()
	if contact != original {
		t.Fatalf("request prepared after rejection Contact = %q, want %q", contact, original)
	}

	sendContact(acceptedSeq, "accepted-contact", 200, accepted)
	sessionEvent(t, successACK)
	requireReinviteSuccessfulMedia(t, f.media)
	request := f.outgoing(t, nil, invite.ReinviteOptions{})
	if contact := sessionHeader(request, "Contact"); contact != accepted {
		t.Fatalf("following request Contact = %q, want accepted %q", contact, accepted)
	}
}
