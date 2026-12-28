package dialog

import (
	"bytes"

	"github.com/sipforge/sipforge-go/sip"
)

// InviteResponseTemplate owns the ordered response headers captured from an
// INVITE. It can build responses concurrently using the current branch info.
type InviteResponseTemplate struct {
	rows     []sip.Header
	inDialog bool
}

// CaptureInviteResponseTemplate copies the headers of a prepared 100 Trying
// response, including the original To and any Timestamp. Set inDialog for a
// response to an in-dialog INVITE. Keep the response live for this call.
func CaptureInviteResponseTemplate(response *sip.Message, inDialog bool) InviteResponseTemplate {
	rows := make([]sip.Header, response.HeaderCount())
	for i := range rows {
		row, _ := response.HeaderAt(i)
		rows[i] = row.Clone()
	}
	return InviteResponseTemplate{rows: rows, inDialog: inDialog}
}

// InDialog reports whether the template was captured for an in-dialog INVITE.
func (t InviteResponseTemplate) InDialog() bool { return t.inDialog }

// Build creates an owned response with the captured header order and the
// current branch's To and Contact where applicable. An empty reason uses the
// status's default phrase. Keep info live for the duration of this call.
func (t InviteResponseTemplate) Build(code int, reason string, info Info) (*sip.Message, error) {
	if reason == "" {
		reason = sip.DefaultReasonPhrase(code)
	}
	message, err := sip.NewResponse(code, []byte(reason))
	if err != nil {
		return nil, err
	}
	for _, row := range t.rows {
		if code != 100 {
			switch {
			case !t.inDialog && row.Type() == sip.HeaderTo:
				row = info.Local
			case bytes.EqualFold(row.WireName(), []byte("Timestamp")):
				continue
			}
		}
		if err := message.AppendHeader(row); err != nil {
			return nil, err
		}
	}
	if code > 100 && code < 300 {
		if err := message.AppendHeader(info.Contact); err != nil {
			return nil, err
		}
	}
	return message, nil
}
