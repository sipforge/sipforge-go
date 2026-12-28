package transfer_test

import (
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transfer"
)

func (p *referWirePeer) inboundTransfer(t *testing.T, method, id string, seq int, to, fields, body string) {
	t.Helper()
	if to == "" {
		to = fmt.Sprintf("<sip:sender@%s>", p.transport.LocalAddr())
	}
	if body != "" {
		fields += "Content-Type: text/plain\r\n"
	}
	p.write(t, fmt.Appendf(nil, "%s sip:sender@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-incoming-%s-%d;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: <sip:recipient@%s>;tag=peer-%s\r\nTo: %s\r\nCall-ID: transfer-%s@example.test\r\nCSeq: %d %s\r\n"+
		"Contact: <sip:recipient@%s;gr=peer-fixture>\r\n%sContent-Length: %d\r\n\r\n%s",
		method, p.transport.LocalAddr(), p.address(), id, seq, p.address(), id, to, id, seq, method, p.address(), fields, len(body), body))
}

func TestREFERAdmissionRecognizesCompactAndRejectsCardinality(t *testing.T) {
	p := newReferWirePeer(t)
	type admission struct {
		target  *sip.URI
		request *sip.Message
		err     error
	}
	events := make(chan admission, 6)
	p.register(t, transfer.ServiceOptions{OnRefer: func(_ *transfer.Service, ev transfer.ReferEvent) bool {
		msg, err := ev.Request.Message().Clone()
		events <- admission{ev.ReferTo, msg, err}
		return true
	}})
	for _, test := range []struct {
		name, fields string
	}{
		{"missing", ""},
		{"repeated-long-and-compact", "Refer-To: <sip:first@example.test>\r\nr: <sip:second@example.test>\r\n"},
		{"multiple-in-one-field", "Refer-To: <sip:first@example.test>, <sip:second@example.test>\r\n"},
		{"malformed", "r: <sip:unclosed@example.test\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			p.inboundTransfer(t, "REFER", test.name, 41, "", test.fields, "")
			p.final(t, 400, "41 REFER")
			select {
			case got := <-events:
				t.Fatalf("invalid REFER reached application: %+v", got)
			default:
			}
		})
	}
	p.inboundTransfer(t, "REFER", "valid-compact", 41, "", "r: sip:compact@example.test\r\n", "pending application approval")
	got := awaitValue(t, events)
	if got.err != nil || got.target == nil || !got.target.Match(referURI(t, "sip:compact@example.test"), sip.SIPURIMatchOptions{}) || got.request == nil ||
		got.request.Body() == nil || string(got.request.Body().Bytes()) != "pending application approval" {
		t.Fatalf("compact REFER application delivery = %+v", got)
	}
	p.expectQuiet(t)
}

func TestREFERTargetDialogAssociationUsesRecipientTags(t *testing.T) {
	p := newReferWirePeer(t)
	observed := make(chan sipforge.DialogKey, 5)
	p.register(t, transfer.ServiceOptions{OnRefer: func(_ *transfer.Service, ev transfer.ReferEvent) bool {
		observed <- ev.TargetDialog
		return true
	}})
	call := p.confirmedDialog(t, true)
	key := call.Info().Key
	for _, test := range []struct {
		name, local, remote string
		matches             bool
	}{
		{"complete", key.LocalTag, key.RemoteTag, true},
		{"wrong-tag", key.LocalTag, "different-tag", false},
		{"incomplete", key.LocalTag, "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := key.CallID + ";local-tag=" + test.local
			if test.remote != "" {
				target += ";remote-tag=" + test.remote
			}
			fields := "Refer-To: <sip:referred@example.test>\r\nTarget-Dialog: " + target + "\r\n"
			p.inboundTransfer(t, "REFER", test.name, 49, "", fields, "")
			got := awaitValue(t, observed)
			if test.matches && got != key || !test.matches && got != (sipforge.DialogKey{}) {
				t.Fatalf("application association = %+v, matches=%t, want call %+v", got, test.matches, key)
			}
			p.expectQuiet(t)
		})
	}
	if call.Info().State != sipforge.DialogConfirmed || call.Info().Key != key {
		t.Fatal("reading Target-Dialog changed the original call")
	}
}

func TestREFERAdmissionRejectsDuplicateOnEstablishedDialog(t *testing.T) {
	p := newReferWirePeer(t)
	deliveries := make(chan struct{}, 1)
	p.register(t, transfer.ServiceOptions{OnRefer: func(*transfer.Service, transfer.ReferEvent) bool {
		deliveries <- struct{}{}
		return true
	}})
	dialog := p.confirmedDialog(t, false)
	info := dialog.Info()
	p.write(t, fmt.Appendf(nil, "REFER sip:sender@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-duplicate-existing;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 49 REFER\r\n"+
		"Contact: <sip:recipient@%s>\r\nRefer-To: <sip:one@example.test>\r\nr: <sip:two@example.test>\r\nContent-Length: 0\r\n\r\n",
		p.transport.LocalAddr(), p.address(), info.Remote.Value(), info.Local.Value(), info.Key.CallID, p.address()))
	p.final(t, 400, "49 REFER")
	select {
	case <-deliveries:
		t.Fatal("duplicate in-dialog Refer-To reached application")
	default:
	}
	if got := dialog.Info(); got.State != sipforge.DialogConfirmed || got.Key != info.Key {
		t.Fatalf("rejected REFER changed the established INVITE dialog: %+v", got)
	}
}
