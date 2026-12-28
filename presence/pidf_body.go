package presence

import (
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

// TupleStatus carries the character values of a PIDF tuple's ID and contact
// and its basic availability. An absent basic status projects as closed.
// DecodePIDF sets Tuple to the corresponding tuple in the returned document.
// The typed Contact omits surrounding XML whitespace. BuildPIDF generates an
// ID when ID is empty. Rich describes the document and is used only on the
// first entry when generating or decoding PIDF.
type TupleStatus struct {
	ID      string
	Open    bool
	Contact string
	Tuple   *PIDFTuple
	Rich    RichPresence
}

// PIDFBodyOptions controls automatic timestamp generation. By default
// BuildPIDF samples time.Now once per nonempty body and uses that UTC time
// for every tuple. Now overrides the clock when given. Supply distinct
// instants for successive bodies of a presentity that need distinct
// timestamps. DisableTimestamps omits timestamps and skips the clock call.
type PIDFBodyOptions struct {
	DisableTimestamps bool
	Now               func() time.Time
}

// BuildPIDF builds an owned application/pidf+xml body for the presentity.
// It emits all supplied tuples in order and preserves supplied XML IDs.
// IDs must be unique. An empty entries slice builds a zero-tuple document.
// Reuse IDs for retained tuples when replacing a publication. Read generated
// IDs from the document returned by DecodePIDF. BuildPIDF snapshots the
// entries before calling a supplied clock.
func BuildPIDF(entity string, entries []TupleStatus, options PIDFBodyOptions) (*sip.Body, error) {
	ids, err := validatePIDFBody(entity, entries, !options.DisableTimestamps)
	if err != nil {
		return nil, err
	}
	doc, err := NewPIDF(entity)
	if err != nil {
		return nil, err
	}
	var timestamp []byte
	if !options.DisableTimestamps && len(entries) != 0 {
		now := options.Now
		if now == nil {
			now = time.Now
		} else {
			entries = slices.Clone(entries)
		}
		timestamp = []byte(now().UTC().Format(time.RFC3339Nano))
	}
	for i, entry := range entries {
		if err := appendPIDFBodyTuple(doc, entry, ids, timestamp); err != nil {
			return nil, fmt.Errorf("%w: tuple %d: %w", ErrInvalidPIDF, i, err)
		}
	}
	if len(entries) != 0 {
		if err := doc.AddRich(entries[0].Rich); err != nil {
			return nil, err
		}
	}
	// The builder created this tree in wire order and validated all its
	// fields through the PIDF setters.
	root := doc.Root()
	size, err := root.EncodedSize(true)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, err)
	}
	if size > xmltree.MaxInputBytes {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	wire := make([]byte, size)
	n, err := root.MarshalTo(wire, true)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, err)
	}
	return sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("pidf+xml")}, wire[:n])
}

func validatePIDFBody(entity string, entries []TupleStatus, timestamps bool) (map[string]struct{}, error) {
	if len(entries) > (xmltree.MaxInputElements-1)/3 || len(entity) > xmltree.MaxInputBytes {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	elementsPerTuple := 3 // tuple, status and basic
	if timestamps {
		elementsPerTuple++
	}
	elements := 1 + len(entries)*elementsPerTuple
	textBudget := xmltree.MaxInputBytes - len(entity)
	ids := make(map[string]struct{}, len(entries))
	if len(entries) != 0 {
		rich := entries[0].Rich
		if len(rich.ID) > textBudget {
			return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
		}
		textBudget -= len(rich.ID)
		noteCopies := 1
		if rich.writesPerson() {
			elements += 3 // person, activities and the activity value
			noteCopies++
		}
		if rich.Note != "" {
			if len(rich.Note) > textBudget/noteCopies {
				return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
			}
			elements += noteCopies
			textBudget -= noteCopies * len(rich.Note)
		}
		if rich.ID != "" {
			if !validPIDFId(rich.ID) {
				return nil, fmt.Errorf("%w: invalid rich occurrence ID", ErrInvalidPIDF)
			}
			ids[rich.ID] = struct{}{}
		}
	}
	for i, entry := range entries {
		if len(entry.ID) > textBudget || len(entry.Contact) > textBudget-len(entry.ID) {
			return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
		}
		textBudget -= len(entry.ID) + len(entry.Contact)
		if entry.Contact != "" {
			elements++
		}
		if entry.ID == "" {
			continue
		}
		if !validPIDFId(entry.ID) {
			return nil, fmt.Errorf("%w: invalid tuple ID at index %d", ErrInvalidPIDF, i)
		}
		if _, exists := ids[entry.ID]; exists {
			return nil, fmt.Errorf("%w: duplicate tuple ID at index %d", ErrInvalidPIDF, i)
		}
		ids[entry.ID] = struct{}{}
	}
	if elements > xmltree.MaxInputElements {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	return ids, nil
}

func appendPIDFBodyTuple(doc *PIDFDocument, entry TupleStatus, ids map[string]struct{}, timestamp []byte) error {
	id := entry.ID
	if id == "" {
		for {
			id = "tuple-" + rand.Text()
			if _, exists := ids[id]; !exists {
				ids[id] = struct{}{}
				break
			}
		}
	}
	tuple, err := doc.appendPIDFTuple(id)
	if err != nil {
		return err
	}
	if err := tuple.SetBasic(entry.Open); err != nil {
		return err
	}
	if entry.Contact != "" {
		if !validPIDFURI(entry.Contact) {
			return fmt.Errorf("%w: invalid contact URI", ErrInvalidPIDF)
		}
		contact, err := escapePIDFText(entry.Contact)
		if err != nil {
			return err
		}
		if err := tuple.SetContact(contact); err != nil {
			return err
		}
	}
	if timestamp != nil {
		return tuple.SetTimestamp(timestamp)
	}
	return nil
}

// DecodePIDF validates a full PIDF body and returns an owned document and
// the typed values of its first eight tuples. Input is read only during
// this call. Tuple views reference the returned document.
func DecodePIDF(input []byte) (*PIDFDocument, []TupleStatus, error) {
	doc, err := ParsePIDF(input)
	if err != nil {
		return nil, nil, err
	}
	doc = doc.Clone()
	root := doc.Root()
	children := root.Children()
	const maxProjection = 8
	status := make([]TupleStatus, 0, min(maxProjection, len(children)))
	scope := pidfAncestorScope(root)
	for _, child := range children {
		tupleScope := scope.child(child)
		if tupleScope.kind(child) != pidfTuple {
			continue
		}
		entry, err := projectPIDFTuple(&PIDFTuple{document: doc, element: child}, tupleScope)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrInvalidPIDF, err)
		}
		status = append(status, entry)
		if len(status) == maxProjection {
			break
		}
	}
	if len(status) != 0 {
		status[0].Rich, _ = doc.richWithScope(scope)
	}
	return doc, status, nil
}

func projectPIDFTuple(tuple *PIDFTuple, scope *pidfScope) (TupleStatus, error) {
	id, err := decodePIDFText(tuple.ID())
	if err != nil {
		return TupleStatus{}, err
	}
	entry := TupleStatus{ID: id, Tuple: tuple}
	for _, child := range tuple.element.Children() {
		childScope := scope.child(child)
		switch childScope.kind(child) {
		case pidfStatus:
			for _, value := range child.Children() {
				if childScope.elementKind(value) == pidfBasic {
					entry.Open, _ = pidfBasicValue(value.Content)
					break
				}
			}
		case pidfContact:
			contact, err := decodePIDFText(child.Content)
			if err != nil {
				return TupleStatus{}, err
			}
			entry.Contact = strings.Trim(contact, " \t\r\n")
		}
	}
	return entry, nil
}
