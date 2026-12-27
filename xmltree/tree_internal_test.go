package xmltree

import (
	"bytes"
	"errors"
	"strconv"
	"testing"
)

func TestAttachmentRejectsCyclesAndKeepsOrderedSnapshots(t *testing.T) {
	root := &Element{Name: []byte("root")}
	child := &Element{Name: []byte("child")}
	other := &Element{Name: []byte("other")}
	attribute := &Attribute{Name: []byte("mode")}

	if err := root.AppendChild(child); err != nil {
		t.Fatal(err)
	}
	if err := root.AppendAttribute(attribute); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"cycle":                child.AppendChild(root),
		"second parent":        other.AppendChild(child),
		"second owner":         other.AppendAttribute(attribute),
		"same child twice":     root.AppendChild(child),
		"same attribute twice": root.AppendAttribute(attribute),
	} {
		if !errors.Is(err, ErrTreeState) {
			t.Errorf("%s returned %v", name, err)
		}
	}
	root.Children()[0] = other
	root.Attributes()[0] = nil
	if root.FindChild([]byte("child"), nil) != child || root.FindAttribute([]byte("mode"), nil) != attribute {
		t.Fatal("editing a structural snapshot modified the tree")
	}
}

func TestParseAcceptsExactAttributeCountLimit(t *testing.T) {
	wire := []byte("<root")
	for i := range MaxInputAttributes {
		wire = append(wire, " a"...)
		wire = strconv.AppendInt(wire, int64(i), 10)
		wire = append(wire, "=''"...)
	}
	exact := append(bytes.Clone(wire), "/>"...)
	root, err := Parse(exact)
	if err != nil || len(root.Attributes()) != MaxInputAttributes {
		t.Fatalf("parse at exact attribute limit: %v", err)
	}
	excess := append(wire, " extra=''/>"...)
	if root, err := Parse(excess); root != nil || !errors.Is(err, ErrLimit) {
		t.Fatalf("parse over attribute limit = %v, %v", root, err)
	}
}
