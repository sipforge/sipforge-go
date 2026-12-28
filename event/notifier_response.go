package event

import (
	"bytes"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// SubscribeResponse selects a final response and permissible application
// metadata. Zero StatusCode selects 200. HasExpires may reduce a positive
// grant. An expiry-zero refresh always receives 200 with Expires zero.
type SubscribeResponse struct {
	StatusCode int
	Reason     string
	Headers    []sip.Header
	Body       *sip.Body
	Expires    uint32
	HasExpires bool
}

type notifierOffer struct {
	expires        uint32
	present        bool
	media          []sip.Header
	malformedMedia bool
	selected       bool
	format         sip.MediaType
}

func readNotifierOffer(in *sipforge.ReceiveContext) (notifierOffer, bool) {
	interval, present, valid := subscriptionExpires(in.Message())
	count := wireFieldCount(in.FrameBytes(), func(name []byte) bool {
		return bytes.EqualFold(name, []byte("Expires"))
	})
	if !valid || count >= 0 && (count > 1 || (count == 1) != present) {
		return notifierOffer{}, false
	}
	offer := readNotifierMediaOffer(in)
	offer.expires, offer.present = interval, present
	return offer, true
}

func readNotifierMediaOffer(in *sipforge.ReceiveContext) notifierOffer {
	rows := acceptRows(in.Message())
	for i, row := range rows {
		rows[i] = row.Clone()
	}
	count := countWireFields(in.FrameBytes(), func(name []byte) bool {
		return bytes.EqualFold(name, []byte("Accept"))
	}, 0)
	return notifierOffer{media: rows, malformedMedia: count >= 0 && count != len(rows)}
}

func (offer notifierOffer) bound(limit uint32) uint32 {
	if offer.present {
		return min(offer.expires, limit)
	}
	return limit
}

func (offer notifierOffer) tooShort(minimum uint32, initial bool) bool {
	return offer.present && offer.expires > 0 && offer.expires < minimum && (!initial || offer.expires < 3600)
}

func (n *Notifier) permitsNotifyBody(offer notifierOffer, body *sip.Body) bool {
	if n.refer {
		return eligibleReferBodyStatus(offer, n.pkg, body) != 0
	}
	if body == nil {
		return true
	}
	media := body.MediaType()
	if n.options.ApplicationNotifyMedia {
		return len(media.Type) != 0 && len(media.Subtype) != 0 &&
			string(media.Type) != "*" && string(media.Subtype) != "*" &&
			!offer.malformedMedia && offer.permitsMedia(n.pkg, media)
	}
	if offer.selected && (len(offer.format.Type) == 0 || !offer.format.Match(media, sip.MediaAllParameters)) {
		return false
	}
	return offer.permitsMedia(n.pkg, media)
}

func referNotifyMedia() sip.MediaType {
	return sip.MediaType{Type: []byte("message"), Subtype: []byte("sipfrag"),
		Parameters: []sip.MediaParameter{{Name: []byte("version"), Value: []byte("2.0")}}}
}

func selectReferNotifyMedia(rows []sip.Header) sip.MediaType {
	selected, _ := SelectNotifyMedia(rows, []NotifyFormat{{Media: referNotifyMedia(), AllowWildcard: true}})
	return selected
}

func eligibleReferBodyStatus(offer notifierOffer, pkg Package, body *sip.Body) int {
	if body == nil || offer.malformedMedia {
		return 0
	}
	status := referBodyStatus(body)
	if status == 0 {
		return 0
	}
	media := body.MediaType()
	if !media.Match(referNotifyMedia(), sip.MediaTypeOnly) {
		return 0
	}
	var version bool
	for _, param := range media.Parameters {
		if bytes.EqualFold(param.Name, []byte("version")) {
			if version || string(param.Value) != "2.0" {
				return 0
			}
			version = true
		}
	}
	if !version {
		media.Parameters = append(media.Parameters, sip.MediaParameter{Name: []byte("version"), Value: []byte("2.0")})
	}
	if !offer.permitsMedia(pkg, media) {
		return 0
	}
	return status
}

func referBodyStatus(body *sip.Body) int {
	line, _, found := bytes.Cut(body.Bytes(), []byte("\r\n"))
	if !found {
		return 0
	}
	status, _, err := sip.ParseStatusLine(line)
	if err != nil {
		return 0
	}
	return status
}

func (offer notifierOffer) permitsMedia(pkg Package, media sip.MediaType) bool {
	if len(offer.media) != 0 {
		return notifyBodyAllowed(offer.media, media)
	}
	if len(pkg.MediaTypes) == 0 {
		return true
	}
	row, _, err := sip.ParseHeaderValue([]byte("Accept"), []byte(pkg.MediaTypes[0]))
	return err == nil && notifyBodyAllowed([]sip.Header{row}, media)
}

func (offer *notifierOffer) selectMedia(pkg Package, selectMedia func([]sip.Header) sip.MediaType) {
	if selectMedia == nil {
		return
	}
	offer.selected = true
	if offer.malformedMedia {
		return
	}
	rows := slices.Clone(offer.media)
	for i, row := range rows {
		rows[i] = row.Clone()
	}
	media := selectMedia(rows)
	if len(media.Type) != 0 && len(media.Subtype) != 0 && string(media.Type) != "*" && string(media.Subtype) != "*" && offer.permitsMedia(pkg, media) {
		offer.format = cloneNotifierMedia(media)
	}
}

func cloneNotifierMedia(media sip.MediaType) sip.MediaType {
	media.Type, media.Subtype = bytes.Clone(media.Type), bytes.Clone(media.Subtype)
	media.Parameters = slices.Clone(media.Parameters)
	for i, param := range media.Parameters {
		media.Parameters[i] = sip.MediaParameter{Name: bytes.Clone(param.Name), Value: bytes.Clone(param.Value)}
	}
	return media
}

// RespondSubscribe submits a final response on the initial SUBSCRIBE. A
// successful positive response keeps the notification state unchanged. Submit
// the current state's NOTIFY separately. An accepted zero grant invokes the
// timeout policy after the response is written.
func (n *Notifier) RespondSubscribe(ctx context.Context, response SubscribeResponse) error {
	return n.respondInitialNotifierRequest(ctx, response, false)
}

// RespondRefer submits a final response to the initial REFER. Acceptance
// uses 200 and retains the configured refer usage duration. Expires,
// HasExpires and response duration headers have no effect on a REFER.
func (n *Notifier) RespondRefer(ctx context.Context, response SubscribeResponse) error {
	return n.respondInitialNotifierRequest(ctx, response, true)
}

func (n *Notifier) respondInitialNotifierRequest(ctx context.Context, response SubscribeResponse, refer bool) error {
	if n == nil || ctx == nil {
		return sipforge.ErrInvalidTransaction
	}
	ctx, cancel := subscriptionSendContext(ctx)
	owned := true
	defer func() {
		if owned {
			cancel()
		}
	}()
	n.mu.Lock()
	if n.dialog == nil || n.initial == nil || n.answering || n.refer != refer {
		n.mu.Unlock()
		return sipforge.ErrDialogState
	}
	var code int
	var grant uint32
	var err error
	if refer {
		code, err = selectReferResponseCode(response.StatusCode)
		grant = n.expires
	} else {
		code, grant, err = n.selectSubscribeResponse(n.initialOffer, response, true)
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	if code != 200 && (n.state != Null || n.pending != nil) {
		n.mu.Unlock()
		return sipforge.ErrDialogState
	}
	in, err := n.initial.Clone()
	if err != nil {
		n.mu.Unlock()
		return err
	}
	dialog, tx := n.dialog.Retain(), n.initialTx.Retain()
	n.initialCancel, n.answering = cancel, true
	owned = false
	n.initialCode = code
	minimum := n.options.MinimumExpires
	n.mu.Unlock()

	defer in.Release()
	defer dialog.Release()
	defer tx.Release()
	var out *sipforge.SendContext
	if refer {
		out, err = dialog.PrepareReferResponse(in, code, response.Reason)
		if err == nil {
			err = appendNotifierResponseMetadata(out.Message(), response)
			if err != nil {
				out.Release()
			}
		}
	} else {
		out, err = prepareNotifierResponse(dialog, in, response, code, grant, minimum)
	}
	if err != nil {
		n.finishInitialResponse(time.Time{}, err, code, grant)
		return err
	}
	result, _, err := tx.SendResponseWithOptions(ctx, out, sipforge.ServerResponseOptions{
		OnComplete: func(at time.Time, err error) { n.finishInitialResponse(at, err, code, grant) },
		ValidateResponse: func(message sipforge.MessageView) error {
			return verifyNotifierResponseFor(message, code, grant, minimum, !refer)
		},
	})
	if err != nil {
		out.Release()
		n.finishInitialResponse(time.Time{}, err, code, grant)
		return err
	}
	return result.Err
}

func selectReferResponseCode(code int) (int, error) {
	if code == 0 {
		return 200, nil
	}
	if code != 200 && (code < 300 || code > 699 || code == 408 || code == 423) {
		return 0, sipforge.ErrInvalidTransaction
	}
	return code, nil
}

func (n *Notifier) selectSubscribeResponse(offer notifierOffer, response SubscribeResponse, initial bool) (int, uint32, error) {
	code := response.StatusCode
	if code == 0 {
		code = 200
	}
	if !initial && offer.present && offer.expires == 0 {
		return 200, 0, nil
	}
	if code != 200 && (code < 300 || code > 699 || code == 408) {
		return 0, 0, sipforge.ErrInvalidTransaction
	}
	short := offer.tooShort(n.options.MinimumExpires, initial)
	if code == 423 && !short {
		return 0, 0, sipforge.ErrInvalidTransaction
	}
	if code == 200 && short {
		return 423, 0, nil
	}
	interval := offer.bound(n.pkg.DefaultExpires)
	if response.HasExpires {
		interval = min(interval, response.Expires)
	}
	return code, interval, nil
}

func (n *Notifier) finishInitialResponse(at time.Time, err error, code int, grant uint32) {
	n.mu.Lock()
	if !n.answering || n.retired {
		n.mu.Unlock()
		return
	}
	n.initialCancel()
	n.initialCancel, n.answering = nil, false
	n.initialCode = 0
	if err != nil {
		n.mu.Unlock()
		return
	}
	n.clearInitialLocked()
	if code != 200 || n.state == Terminated {
		n.retireLocked()
		n.mu.Unlock()
		return
	}
	n.accepted = true
	if n.refreshed {
		n.mu.Unlock()
		return
	}
	if n.pending != nil && grant < n.expires {
		n.pending.cancel()
	}
	n.expires = grant
	n.deadline = at.Add(time.Duration(grant) * time.Second)
	if grant != 0 {
		n.armTimeoutLocked(n.deadline)
	}
	n.mu.Unlock()
	if grant == 0 {
		n.offerTimeout()
	}
	n.flushState()
}

func prepareNotifierResponse(dialog *sipforge.Dialog, in *sipforge.ReceiveContext, selected SubscribeResponse, code int, grant, minimum uint32) (*sipforge.SendContext, error) {
	reason := selected.Reason
	if selected.StatusCode != 0 && selected.StatusCode != code && code == 423 {
		reason = ""
	}
	out, err := dialog.PrepareSubscribeResponse(in, code, reason)
	if err != nil {
		return nil, err
	}
	message := out.Message()
	switch code {
	case 200:
		err = appendNotifierInterval(message, "Expires", grant)
	case 423:
		err = appendNotifierInterval(message, "Min-Expires", minimum)
	}
	if err == nil {
		err = appendNotifierResponseMetadata(message, selected)
	}
	if err != nil {
		out.Release()
		return nil, err
	}
	return out, nil
}

func appendNotifierResponseMetadata(message *sip.Message, selected SubscribeResponse) error {
	for _, row := range selected.Headers {
		if !reservedNotifierResponseField(row) {
			if err := message.AppendHeader(row); err != nil {
				return err
			}
		}
	}
	if selected.Body != nil {
		return message.SetBody(selected.Body)
	}
	return nil
}

func appendNotifierInterval(message *sip.Message, name string, interval uint32) error {
	row, _, err := sip.ParseHeaderValue([]byte(name), strconv.AppendUint(nil, uint64(interval), 10))
	if err != nil {
		return err
	}
	return message.AppendHeader(row)
}

func reservedNotifierResponseField(row sip.Header) bool {
	switch strings.ToLower(string(row.WireName())) {
	case "event", "o", "subscription-state", "expires", "min-expires", "via", "v", "from", "f", "to", "t",
		"call-id", "i", "cseq", "record-route", "contact", "m", "content-length", "l", "content-type", "c":
		return true
	default:
		return false
	}
}

func verifyNotifierResponse(message sipforge.MessageView, code int, grant, minimum uint32) error {
	return verifyNotifierResponseFor(message, code, grant, minimum, true)
}

func verifyNotifierResponseFor(message sipforge.MessageView, code int, grant, minimum uint32, interval bool) error {
	if message.StatusCode() != code || code == 200 && !hasNotifierGRUUContact(message) {
		return sipforge.ErrInvalidTransaction
	}
	var expires, minExpires bool
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		switch strings.ToLower(string(row.WireName())) {
		case "event", "o", "subscription-state":
			return sipforge.ErrInvalidTransaction
		case "expires":
			value, ok := row.NumericValue()
			if !interval || code != 200 || expires || !ok || value != uint64(grant) {
				return sipforge.ErrInvalidTransaction
			}
			expires = true
		case "min-expires":
			value, ok := row.NumericValue()
			if !interval || code != 423 || minExpires || !ok || value != uint64(minimum) {
				return sipforge.ErrInvalidTransaction
			}
			minExpires = true
		}
	}
	if (interval && code == 200) != expires || (interval && code == 423) != minExpires {
		return sipforge.ErrInvalidTransaction
	}
	return nil
}

func hasNotifierGRUUContact(message sipforge.MessageView) bool {
	found := false
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		name := row.WireName()
		if !bytes.EqualFold(name, []byte("Contact")) && !bytes.EqualFold(name, []byte("m")) {
			continue
		}
		addr, ok := row.Address()
		if found || !ok || addr.Wildcard() || !isSubscriptionGRUU(addr.URI()) {
			return false
		}
		found = true
	}
	return found
}
