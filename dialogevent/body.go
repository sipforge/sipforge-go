package dialogevent

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

// BuildBody composes an owned application/dialog-info+xml body from data.
// The caller chooses its entity, version, visible dialogs and stable IDs.
// Use full state for an empty document. A build failure sends no message.
func BuildBody(data DocumentData) (*sip.Body, error) {
	if data.State != "full" && data.State != "partial" ||
		data.State == "partial" && len(data.Dialogs) == 0 {
		return nil, fmt.Errorf("%w: invalid state for dialog-info body", ErrInvalidDocument)
	}
	if len(data.Entity) > xmltree.MaxInputBytes || len(data.Dialogs) > (xmltree.MaxInputElements-1)/2 {
		return nil, xmltree.ErrLimit
	}
	if !validDialogURI(data.Entity) || !validDialogXMLText(data.Entity) {
		return nil, fmt.Errorf("%w: invalid dialog-info entity", ErrInvalidDocument)
	}

	w := dialogXMLWriter{}
	w.output.buffer.WriteString(xml.Header)
	w.encoder = xml.NewEncoder(&w.output)
	w.start("dialog-info", []xml.Attr{
		wireDialogAttribute("xmlns", Namespace),
		wireDialogAttribute("version", strconv.FormatUint(uint64(data.Version), 10)),
		wireDialogAttribute("state", data.State),
		wireDialogAttribute("entity", data.Entity),
	})
	ids := make(map[string]struct{}, len(data.Dialogs))
	for _, row := range data.Dialogs {
		if err := validateBodyDialog(row); err != nil {
			return nil, err
		}
		if _, exists := ids[row.ID]; exists {
			return nil, fmt.Errorf("%w: duplicate dialog ID", ErrInvalidDocument)
		}
		ids[row.ID] = struct{}{}
		w.dialog(row)
		if w.err != nil {
			return nil, w.err
		}
	}
	w.end("dialog-info")
	if w.err != nil {
		return nil, w.err
	}
	if err := w.encoder.Flush(); err != nil {
		return nil, err
	}
	return sip.NewBody(dialogMedia(), w.output.buffer.Bytes())
}

func dialogMedia() sip.MediaType {
	return sip.MediaType{Type: []byte("application"), Subtype: []byte("dialog-info+xml")}
}

func dialogFields(d *DialogInfo) [13]*string {
	return [13]*string{
		&d.ID, &d.CallID, &d.LocalTag, &d.RemoteTag, &d.Direction, &d.State, &d.Duration,
		&d.Local.Identity, &d.Local.Display, &d.Local.Target,
		&d.Remote.Identity, &d.Remote.Display, &d.Remote.Target,
	}
}

func validateBodyDialog(d DialogInfo) error {
	for _, field := range dialogFields(&d) {
		value := *field
		if len(value) > xmltree.MaxInputBytes {
			return xmltree.ErrLimit
		}
		if !validDialogXMLText(value) {
			return fmt.Errorf("%w: invalid XML text in dialog", ErrInvalidDocument)
		}
	}
	if d.ID == "" || !validDialogState(d.State) ||
		d.Direction != "" && d.Direction != "initiator" && d.Direction != "recipient" ||
		d.Duration != "" && !validDialogDuration(d.Duration) {
		return fmt.Errorf("%w: invalid dialog fields", ErrInvalidDocument)
	}
	for _, party := range [...]Participant{d.Local, d.Remote} {
		if party.Identity == "" && party.Display != "" ||
			party.Identity != "" && !validDialogURI(party.Identity) ||
			party.Target != "" && !validDialogURI(party.Target) {
			return fmt.Errorf("%w: invalid dialog participant", ErrInvalidDocument)
		}
	}
	return nil
}

func validDialogXMLText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 && r != '\t' && r != '\r' && r != '\n' || r == 0xfffe || r == 0xffff {
			return false
		}
	}
	return true
}

type dialogXMLBuffer struct{ buffer bytes.Buffer }

func (b *dialogXMLBuffer) Write(p []byte) (int, error) {
	if len(p) > xmltree.MaxInputBytes-b.buffer.Len() {
		return 0, xmltree.ErrLimit
	}
	return b.buffer.Write(p)
}

type dialogXMLWriter struct {
	output               dialogXMLBuffer
	encoder              *xml.Encoder
	elements, attributes int
	err                  error
}

func wireDialogAttribute(name, value string) xml.Attr {
	return xml.Attr{Name: xml.Name{Local: name}, Value: value}
}

func (w *dialogXMLWriter) emit(token xml.Token) {
	if w.err == nil {
		w.err = w.encoder.EncodeToken(token)
	}
}

func (w *dialogXMLWriter) start(name string, attributes []xml.Attr) {
	if w.err != nil {
		return
	}
	w.elements++
	w.attributes += len(attributes)
	if w.elements > xmltree.MaxInputElements || w.attributes > xmltree.MaxInputAttributes {
		w.err = xmltree.ErrLimit
		return
	}
	w.emit(xml.StartElement{Name: xml.Name{Local: name}, Attr: attributes})
}

func (w *dialogXMLWriter) end(name string) {
	w.emit(xml.EndElement{Name: xml.Name{Local: name}})
}

func (w *dialogXMLWriter) leaf(name, value string, attributes []xml.Attr) {
	w.start(name, attributes)
	if value != "" {
		w.emit(xml.CharData(value))
	}
	w.end(name)
}

func (w *dialogXMLWriter) dialog(d DialogInfo) {
	attributes := []xml.Attr{wireDialogAttribute("id", d.ID)}
	for _, attr := range [...]xml.Attr{
		wireDialogAttribute("call-id", d.CallID), wireDialogAttribute("local-tag", d.LocalTag),
		wireDialogAttribute("remote-tag", d.RemoteTag), wireDialogAttribute("direction", d.Direction),
	} {
		if attr.Value != "" {
			attributes = append(attributes, attr)
		}
	}
	w.start("dialog", attributes)
	w.leaf("state", d.State, nil)
	if d.Duration != "" {
		w.leaf("duration", d.Duration, nil)
	}
	w.participant("local", d.Local)
	w.participant("remote", d.Remote)
	w.end("dialog")
}

func (w *dialogXMLWriter) participant(name string, party Participant) {
	if party == (Participant{}) {
		return
	}
	w.start(name, nil)
	if party.Identity != "" {
		var attrs []xml.Attr
		if party.Display != "" {
			attrs = append(attrs, wireDialogAttribute("display", party.Display))
		}
		w.leaf("identity", party.Identity, attrs)
	}
	if party.Target != "" {
		w.leaf("target", "", []xml.Attr{wireDialogAttribute("uri", party.Target)})
	}
	w.end(name)
}
