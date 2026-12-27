package message

import "testing"

func TestCompositionXMLSchemaDateTime(t *testing.T) {
	for _, test := range []struct {
		value string
		valid bool
	}{
		{"2026-03-19T13:45:00+02:00", true},
		{"2024-02-29T24:00:00.000-14:00", true},
		{"12345678901200-02-29T00:00:01.123456789012", true},
		{"-0400-02-29T18:15:00Z", true},
		{"2016-12-31T23:59:60Z", true},
		{"0000-01-01T12:00:00Z", false},
		{"01999-01-01T00:00:00Z", false},
		{"1900-02-29T00:00:00Z", false},
		{"2024-04-31T00:00:00Z", false},
		{"2024-02-29T24:00:00.001Z", false},
		{"2024-02-29T00:00:00+14:01", false},
		{"2024-02-29T00:00:00-03:60", false},
		{"2024-02-29T00:00:00.Z", false},
		{"2024-02-29T00:00:00z", false},
	} {
		if got := validCompositionDateTime(test.value); got != test.valid {
			t.Errorf("validCompositionDateTime(%q) = %t, want %t", test.value, got, test.valid)
		}
	}
}

func TestCompositionXMLSchemaPositiveRefresh(t *testing.T) {
	for _, value := range []string{"1", "090", "+090", "184467440737095516160000000000000"} {
		if !validCompositionRefresh(value) {
			t.Errorf("rejected positive refresh %q", value)
		}
	}
	for _, value := range []string{"", "+", "0", "+000", "-1", "1.5", "1e9", "０２"} {
		if validCompositionRefresh(value) {
			t.Errorf("accepted invalid refresh %q", value)
		}
	}
}
