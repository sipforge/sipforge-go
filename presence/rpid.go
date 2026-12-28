package presence

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"iter"

	"github.com/sipforge/sipforge-go/xmltree"
)

const (
	pidfDataModelNamespace = "urn:ietf:params:xml:ns:pidf:data-model"
	rpidNamespace          = "urn:ietf:params:xml:ns:pidf:rpid"
)

// Activity is a scalar rich presence activity.
type Activity uint8

const (
	ActivityUnknown Activity = iota // Missing, explicit unknown or unsupported activity.
	ActivityAway                    // Away from the communication device.
	ActivityBusy                    // Busy with another activity.
)

// RichPresence carries an occurrence ID, a scalar activity and a descriptive
// note. The strings are independent of any document used to read the record.
type RichPresence struct {
	ID       string
	Activity Activity
	Note     string
}

func (record RichPresence) writesPerson() bool {
	return record.ID != "" || record.Activity == ActivityAway || record.Activity == ActivityBusy
}

// AddRich appends a person for a supplied ID or a known activity. It
// generates an ID when needed and keeps IDs unique across persons,
// activities and tuples. It preserves an existing compatibility note on
// the first tuple, or at the root when the document has no tuples. A note
// alone fills that location. An empty record leaves the document unchanged.
func (d *PIDFDocument) AddRich(record RichPresence) (err error) {
	root := d.Root()
	if root == nil || record.Activity > ActivityBusy {
		return ErrInvalidPIDF
	}
	if !record.writesPerson() && record.Note == "" {
		return nil
	}
	scope := pidfAncestorScope(root)
	noteParent, noteScope := root, scope
	noteParentKind := pidfPresence
	var outer []*xmltree.Element
	var note *xmltree.Element
	if record.Note != "" {
		if tuple, tupleScope := firstRichChild(root, scope, pidfQName{PIDFNamespace, "tuple"}); tuple != nil {
			noteParent, noteScope = tuple, tupleScope
			noteParentKind = pidfTuple
			outer = []*xmltree.Element{root}
		}
		if existing, _ := firstRichChild(noteParent, noteScope, pidfQName{PIDFNamespace, "note"}); existing == nil {
			note, err = newPIDFChild(noteParent, "note")
			if err != nil {
				return err
			}
		}
	}
	if note == nil && !record.writesPerson() {
		return nil
	}
	escaped, err := escapePIDFNote(record.Note)
	if err != nil {
		return err
	}
	if note != nil {
		note.Content = bytes.Clone(escaped)
	}
	var person *xmltree.Element
	if record.writesPerson() {
		idInUse := func(id string) bool {
			return d.findTuple(id, nil) != nil || richIDInUse(root, scope, id)
		}
		id := record.ID
		if id == "" {
			id = "person-" + rand.Text()
			for idInUse(id) {
				id = "person-" + rand.Text()
			}
		} else if len(id) > xmltree.MaxInputBytes || !validPIDFId(id) || idInUse(id) {
			return fmt.Errorf("%w: invalid or duplicate person ID", ErrInvalidPIDF)
		}
		person = makeRichPerson(id, record.Activity, escaped)
	}
	defer func() {
		if err != nil {
			noteParent.RemoveChild(note)
			root.RemoveChild(person)
		}
	}()
	if person != nil {
		if err := root.AppendChild(person); err != nil {
			return err
		}
	}
	if note != nil {
		if err := insertPIDFChild(noteParent, note, noteParentKind, pidfNote, outer...); err != nil {
			return err
		}
	}
	size, err := root.EncodedSize(true)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidPIDF, err)
	}
	if size > xmltree.MaxInputBytes {
		return fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	return validatePIDFTree(root, false)
}

func richIDInUse(root *xmltree.Element, scope *pidfScope, id string) bool {
	for value := range richIDFields(root, scope) {
		if existing, err := decodePIDFText(value); err == nil && existing != "" && existing == id {
			return true
		}
	}
	return false
}

// Yield the required person IDs and any optional activities IDs. Only the
// direct roles in the selected vocabulary assign IDs through this profile.
func richIDFields(root *xmltree.Element, scope *pidfScope) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for _, person := range root.Children() {
			personScope := scope.child(person)
			if personScope.richName(person) != (pidfQName{pidfDataModelNamespace, "person"}) {
				continue
			}
			if !yield(pidfAttributeValue(person, "id")) {
				return
			}
			for _, child := range person.Children() {
				if personScope.child(child).richName(child) != (pidfQName{rpidNamespace, "activities"}) {
					continue
				}
				if id := findPIDFAttribute(child, "id"); id != nil && !yield(id.Value) {
					return
				}
			}
		}
	}
}

func (d *PIDFDocument) validateRichIDs() error {
	root := d.Root()
	scope := pidfAncestorScope(root)
	ids := make(map[string]struct{})
	addID := func(value []byte) error {
		id, err := decodePIDFText(value)
		if err != nil || !validPIDFId(id) {
			return fmt.Errorf("%w: invalid tuple, person or activities ID", ErrInvalidPIDF)
		}
		if _, exists := ids[id]; exists {
			return fmt.Errorf("%w: duplicate tuple, person or activities ID", ErrInvalidPIDF)
		}
		ids[id] = struct{}{}
		return nil
	}
	for _, child := range root.Children() {
		if scope.elementKind(child) == pidfTuple {
			if err := addID(pidfAttributeValue(child, "id")); err != nil {
				return err
			}
		}
	}
	for value := range richIDFields(root, scope) {
		if err := addID(value); err != nil {
			return err
		}
	}
	return nil
}

func makeRichPerson(id string, activity Activity, escapedNote []byte) *xmltree.Element {
	// The fixed XML names are valid and each append attaches a new node or attribute.
	person, _ := xmltree.NewElement([]byte("dm:person"))
	_ = person.AppendAttribute(&xmltree.Attribute{Name: []byte("xmlns:dm"), Value: []byte(pidfDataModelNamespace)})
	_ = person.AppendAttribute(&xmltree.Attribute{Name: []byte("xmlns:rpid"), Value: []byte(rpidNamespace)})
	_ = person.AppendAttribute(&xmltree.Attribute{Name: []byte("id"), Value: []byte(id)})
	activities, _ := xmltree.NewElement([]byte("rpid:activities"))
	var local string
	switch activity {
	case ActivityAway:
		local = "away"
	case ActivityBusy:
		local = "busy"
	default:
		local = "unknown"
	}
	value, _ := xmltree.NewElement([]byte("rpid:" + local))
	_ = activities.AppendChild(value)
	_ = person.AppendChild(activities)
	if len(escapedNote) != 0 {
		note, _ := xmltree.NewElement([]byte("dm:note"))
		note.Content = escapedNote
		_ = person.AppendChild(note)
	}
	return person
}

// Rich projects the first qualified person's first activity. It selects a
// note from the person's first activities block, the person, the first
// tuple or the root in that order. The boolean reports whether a person or
// a note was found. Activity time windows remain available as raw XML.
func (d *PIDFDocument) Rich() (RichPresence, bool) {
	return d.richWithScope(pidfAncestorScope(d.Root()))
}

func (d *PIDFDocument) richWithScope(scope *pidfScope) (RichPresence, bool) {
	root := d.Root()
	person, personScope := firstRichChild(root, scope, pidfQName{pidfDataModelNamespace, "person"})
	var record RichPresence
	var note *xmltree.Element
	if person != nil {
		record.ID, _ = decodePIDFText(pidfAttributeValue(person, "id"))
		if activities, activitiesScope := firstRichChild(person, personScope, pidfQName{rpidNamespace, "activities"}); activities != nil {
			record.Activity, note = projectRichActivity(activities, activitiesScope)
		}
		if note == nil {
			note, _ = firstRichChild(person, personScope, pidfQName{pidfDataModelNamespace, "note"})
		}
	}
	if note == nil {
		if tuple, tupleScope := firstRichChild(root, scope, pidfQName{PIDFNamespace, "tuple"}); tuple != nil {
			note, _ = firstRichChild(tuple, tupleScope, pidfQName{PIDFNamespace, "note"})
		}
	}
	if note == nil {
		note, _ = firstRichChild(root, scope, pidfQName{PIDFNamespace, "note"})
	}
	if note != nil {
		record.Note, _ = decodePIDFText(note.Content)
	}
	return record, person != nil || note != nil
}

func projectRichActivity(activities *xmltree.Element, scope *pidfScope) (Activity, *xmltree.Element) {
	var activity Activity
	var firstValue bool
	var note *xmltree.Element
	for _, child := range activities.Children() {
		name := scope.child(child).richName(child)
		if name == (pidfQName{rpidNamespace, "note"}) {
			if note == nil {
				note = child
			}
		} else if !firstValue {
			firstValue = true
			switch name {
			case pidfQName{rpidNamespace, "away"}:
				activity = ActivityAway
			case pidfQName{rpidNamespace, "busy"}:
				activity = ActivityBusy
			}
		}
		if note != nil && firstValue {
			break
		}
	}
	return activity, note
}

func firstRichChild(parent *xmltree.Element, scope *pidfScope, name pidfQName) (*xmltree.Element, *pidfScope) {
	for _, child := range parent.Children() {
		childScope := scope.child(child)
		if childScope.richName(child) == name {
			return child, childScope
		}
	}
	return nil, nil
}

func (scope *pidfScope) richName(node *xmltree.Element) pidfQName {
	prefix, local, ok := splitPIDFQName(node.Name)
	if !ok {
		return pidfQName{}
	}
	for current := scope; current != nil; current = current.parent {
		if uri, exists := current.bindings[prefix]; exists {
			return pidfQName{space: uri, local: local}
		}
	}
	return pidfQName{local: local}
}
