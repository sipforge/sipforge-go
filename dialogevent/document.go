package dialogevent

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/sipforge/sipforge-go/xmltree"
)

const (
	// Namespace identifies the RFC 4235 dialog-info XML vocabulary.
	Namespace = "urn:ietf:params:xml:ns:dialog-info"
	// MediaType is the SIP media type of a dialog-info notification.
	MediaType = "application/dialog-info+xml"
)

// ErrInvalidDocument identifies invalid dialog-info XML or document values.
var ErrInvalidDocument = errors.New("invalid dialog-info document")

// Participant describes the local or remote end of a reported dialog.
// Identity and Display describe the first reported identity.
type Participant struct{ Identity, Display, Target string }

// DialogInfo is the typed projection of one reported dialog. Omitted
// optional fields have empty strings.
type DialogInfo struct {
	ID, CallID, LocalTag, RemoteTag, Direction, State, Duration string
	Local, Remote                                               Participant
}

// Position holds the document metadata and its first dialog, when present.
// Element is an editable copy of the first dialog's lexical XML element.
type Position struct {
	State, Entity string
	Dialog        DialogInfo
	Element       *xmltree.Element
}

// Status describes one document position. The zero value represents the
// absence of a document.
type Status struct{ Position *Position }

// DocumentData carries the document version, metadata and ordered dialogs.
type DocumentData struct {
	State, Entity string
	Version       uint32
	Dialogs       []DialogInfo
}

// Document owns an immutable dialog-info document. Its methods may be used
// concurrently. Accessors return independent data that callers can edit.
type Document struct {
	root, firstDialog *xmltree.Element
	data              DocumentData
}

// ParseDocument parses exactly src's length and owns its lexical data. It
// accepts bounded UTF-8 XML 1.0 using the xmltree lexical profile.
func ParseDocument(src []byte) (*Document, error) {
	if len(src) > xmltree.MaxInputBytes {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDocument, xmltree.ErrLimit)
	}
	root, err := xmltree.ParseWithOptions(bytes.Clone(src), xmltree.ParseOptions{CaseSensitiveEndTags: true})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDocument, err)
	}
	return parseDialogDocument(root)
}

// ParseStatus parses a document and returns its independent status projection.
func ParseStatus(src []byte) (Status, error) {
	doc, err := ParseDocument(src)
	if err != nil {
		return Status{}, err
	}
	return doc.Status(), nil
}

// Root returns an independently editable copy of the lexical document root.
// The tree preserves the original attribute and element spellings and order.
func (d *Document) Root() *xmltree.Element {
	if d == nil {
		return nil
	}
	return d.root.Clone()
}

// Version returns the document version as an unsigned 32-bit integer.
func (d *Document) Version() uint32 {
	if d == nil {
		return 0
	}
	return d.data.Version
}

// Data returns an independent snapshot of the typed document.
func (d *Document) Data() DocumentData {
	if d == nil {
		return DocumentData{}
	}
	data := d.data
	data.Dialogs = slices.Clone(data.Dialogs)
	return data
}

// Status returns the document metadata and at most its first dialog. An
// empty document still has one position with no dialog element.
func (d *Document) Status() Status {
	if d == nil || d.root == nil {
		return Status{}
	}
	position := &Position{State: d.data.State, Entity: d.data.Entity, Element: d.firstDialog.Clone()}
	if len(d.data.Dialogs) != 0 {
		position.Dialog = d.data.Dialogs[0]
	}
	return Status{Position: position}
}
