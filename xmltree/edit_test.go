package xmltree_test

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/sipforge/sipforge-go/xmltree"
)

func TestOrderedTreeAttachmentEditing(t *testing.T) {
	root, err := xmltree.Parse([]byte("<Root before=\"1\" after=\"2\"><First/><Last/></Root>"))
	if err != nil {
		t.Fatal(err)
	}
	child, err := xmltree.NewElement([]byte("Middle"))
	if err != nil {
		t.Fatal(err)
	}
	if err := root.InsertChild(3, child); !errors.Is(err, xmltree.ErrTreeState) {
		t.Fatalf("out-of-range insertion = %v", err)
	}
	if err := root.InsertChild(1, child); err != nil {
		t.Fatal(err)
	}
	if err := child.InsertChild(0, root); !errors.Is(err, xmltree.ErrTreeState) {
		t.Fatalf("cyclic insertion = %v", err)
	}
	if err := root.InsertChild(0, child); !errors.Is(err, xmltree.ErrTreeState) {
		t.Fatalf("reattachment without detaching = %v", err)
	}
	if got := root.Children(); len(got) != 3 || string(got[0].Name) != "First" || got[1] != child || string(got[2].Name) != "Last" {
		t.Fatalf("inserted child order = %v", got)
	}
	if !root.RemoveChild(child) || root.RemoveChild(child) {
		t.Fatal("removing a child did not detach exactly once")
	}
	if err := root.AppendChild(child); err != nil {
		t.Fatal(err)
	}
	attr := root.Attributes()[0]
	if !root.RemoveAttribute(attr) || root.RemoveAttribute(attr) {
		t.Fatal("removing an attribute did not detach exactly once")
	}
	if err := child.AppendAttribute(attr); err != nil {
		t.Fatal(err)
	}

	want := []byte("<Root after=\"2\"><First/><Last/><Middle before=\"1\"/></Root>")
	dst := make([]byte, len(want))
	n, err := root.MarshalTo(dst, false)
	if err != nil || n != len(want) || !bytes.Equal(dst, want) {
		t.Fatalf("ordered edits rendered %q, n=%d, err=%v", dst, n, err)
	}
}

func TestXMLTreeExactSizingWithDeclaration(t *testing.T) {
	node, err := xmltree.Parse([]byte("<𐀀:n xmlns:𐀀=\"urn:test\" y=\"猫\">value&amp;&#65;</𐀀:n>"))
	if err != nil {
		t.Fatal(err)
	}
	for _, declaration := range []bool{false, true} {
		size, err := node.EncodedSize(declaration)
		if err != nil {
			t.Fatal(err)
		}
		dst := bytes.Repeat([]byte{0xD5}, size+1)
		written, err := node.MarshalTo(dst[:size:size], declaration)
		if err != nil || written != size || dst[size] != 0xD5 {
			t.Fatalf("declaration=%t, size=%d, written=%d, guard=%x, error=%v", declaration, size, written, dst[size], err)
		}
		if n, err := node.MarshalTo(dst[:size-1:size-1], declaration); !errors.Is(err, io.ErrShortBuffer) || n != 0 {
			t.Fatalf("short destination declaration=%t returned %d, %v", declaration, n, err)
		}
	}
	node.Content = []byte("bare &")
	if size, err := node.EncodedSize(false); size != 0 || !errors.Is(err, xmltree.ErrInvalidXML) {
		t.Fatalf("sizing invalid content = %d, %v", size, err)
	}
}

func TestXMLTreeCaseSensitiveClosingNameOption(t *testing.T) {
	input := []byte("<p:Root xmlns:p=\"urn:test\"><p:Item/></p:root>")
	if _, err := xmltree.Parse(input); err != nil {
		t.Fatalf("default lexical comparison failed: %v", err)
	}
	strict := xmltree.ParseOptions{CaseSensitiveEndTags: true}
	if root, err := xmltree.ParseWithOptions(input, strict); root != nil || !errors.Is(err, xmltree.ErrInvalidXML) {
		t.Fatalf("case-sensitive parser accepted a mismatched end tag: %v, %v", root, err)
	}
	if root, err := xmltree.ParseWithOptions([]byte("<𐀀:n xmlns:𐀀=\"urn:test\"></𐀀:n>"), strict); err != nil || string(root.Name) != "𐀀:n" {
		t.Fatalf("case-sensitive parser did not preserve the XML name: %v, %v", root, err)
	}
}
