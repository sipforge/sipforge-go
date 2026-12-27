package xmltree

import (
	"errors"
	"testing"
)

func TestParseFifthEditionNameBoundaries(t *testing.T) {
	const rootName = "\U00010000:A\U000EFFFF"
	const attributeName = "a:\U0001E900:b"
	root, err := Parse([]byte("<" + rootName + " " + attributeName + "='value'></\U00010000:a\U000EFFFF>"))
	if err != nil {
		t.Fatal(err)
	}
	if string(root.Name) != rootName || cap(root.Name) != len(root.Name) {
		t.Fatalf("opening name = %q with capacity %d", root.Name, cap(root.Name))
	}
	attributes := root.Attributes()
	if len(attributes) != 1 || string(attributes[0].Name) != attributeName || string(attributes[0].Value) != "value" {
		t.Fatalf("attributes = %+v", attributes)
	}
	for _, invalid := range []string{
		"<\U000F0000/>",
		"<\u00B7A/>",
		"<\u00C0></\u00E0>",
	} {
		tree, err := Parse([]byte(invalid))
		if tree != nil || !errors.Is(err, ErrInvalidXML) {
			t.Errorf("Parse(%q) returned tree %p and error %v", invalid, tree, err)
		}
	}
}

func TestParseXMLMiscAndAttributeBoundaries(t *testing.T) {
	const document = "\ufeff<?xml version = '1.0' encoding='utf-8' standalone='yes'?>" +
		"<!--literal & text--><?p literal & data?><R a='&amp;' b='\"'/>"
	if root, err := Parse([]byte(document)); err != nil || root == nil {
		t.Fatalf("Parse(%q) returned tree %p and error %v", document, root, err)
	}
	for _, invalid := range []string{
		"<?xml?><R/>",
		" <?xml version='1.0'?><R/>",
		"<?xml version='1.0' encoding='UTF-16'?><R/>",
		"<?XML version='1.0'?><R/>",
		"<?xml version='1.0' standalone='no' encoding='UTF-8'?><R/>",
		"<R a='x'a='y'/>",
		"<R a='x' a='y'/>",
		"<!--ends with a dash---><R/>",
		"<!--\x00--><R/>",
		"<?p \x00?><R/>",
		"<R>leaf<!--markup-->more</R>",
	} {
		tree, err := Parse([]byte(invalid))
		if tree != nil || !errors.Is(err, ErrInvalidXML) {
			t.Errorf("Parse(%q) returned tree %p and error %v", invalid, tree, err)
		}
	}
}
