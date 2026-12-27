package sip

import "testing"

func TestMessageMediaTypesAndIndependentCopy(t *testing.T) {
	const fixture = " Application / OCTET-STREAM ; profile=sample; note=\"a; b\\\"c\\\\d\";empty=\"\" "
	src := []byte(fixture)
	media, err := parseMessageMediaType(src)
	if err != nil || string(media.major) != "Application" || string(media.subtype) != "OCTET-STREAM" || len(media.parameters) != 3 {
		t.Fatalf("media = %+v, %v", media, err)
	}
	for i, want := range [][2]string{{"profile", "sample"}, {"note", "a; b\"c\\d"}, {"empty", ""}} {
		if got := media.parameters[i]; string(got.name) != want[0] || string(got.value) != want[1] {
			t.Errorf("parameter %d = %q:%q, want %q", i, got.name, got.value, want)
		}
	}
	clone := media.clone()
	if string(src) != fixture {
		t.Fatal("media parse or clone modified source")
	}
	clear(src)
	if string(clone.major) != "Application" || string(clone.parameters[0].name) != "profile" || string(clone.parameters[0].value) != "sample" {
		t.Fatal("media clone retained dependencies on parsed bytes")
	}
	for _, invalid := range []string{"", "text", "text/", "text/plain;", "text/plain;x", "text/plain;x=", "text/plain;x=\"unclosed", "text/plain;bad name=value"} {
		if _, err := parseMessageMediaType([]byte(invalid)); err == nil {
			t.Errorf("invalid media accepted: %q", invalid)
		}
	}
}
