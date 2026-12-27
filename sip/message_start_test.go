package sip

import (
	"bytes"
	"errors"
	"testing"
)

func TestPrivateMessageStartLineRequestMethodsAndTargets(t *testing.T) {
	for _, tc := range []struct {
		method, target, version string
		scheme, host            string
	}{
		{"INVITE", "sip:alice@example.net", "SIP/2.0", "sip", "example.net"},
		{"ACK", "sip:alice@example.net", "SIP/2.0", "sip", "example.net"},
		{"OPTIONS", "sip:alice@example.net", "Sip/2.0", "sip", "example.net"},
		{"BYE", "sip:alice@example.net", "SIP/2.0", "sip", "example.net"},
		{"CANCEL", "sip:alice@example.net", "SIP/2.0", "sip", "example.net"},
		{"REGISTER", "sip:example.net", "sip/2.0", "sip", "example.net"},
		{"invite", "sip:alice@example.net", "SIP/2.0", "sip", "example.net"},
		{"Team.Sync", "sips:alice@[2001:DB8::7]:5061", "sIp/2.0", "sips", "2001:DB8::7"},
		{"team.sync", "sips:alice@[2001:DB8::7]:5061", "SIP/2.0", "sips", "2001:DB8::7"},
		{"X-Example", "sips:al%40ice:secret@Example.NET;transport=tcp?subject=a%26b", "SIP/2.0", "sips", "Example.NET"},
		{"INVITE", "tel:+12025550123", "SIP/2.0", "tel", ""},
		{"OPTIONS", "tel:555-0123;phone-context=example.net", "SIP/2.0", "tel", ""},
		{"OPTIONS", "https://[2001:DB8::7]:443/a%2Fb?q=Hi", "SIP/2.0", "https", ""},
		{"OPTIONS", "urn:example:meeting", "SIP/2.0", "urn", ""},
	} {
		t.Run(tc.method+"/"+tc.target, func(t *testing.T) {
			line := tc.method + " " + tc.target + " " + tc.version
			const guard = "\r\nX-Adjacent: untouched\r\n\x00"
			exact := make([]byte, len(line))
			copy(exact, line)
			backing := []byte(line + guard)
			for _, input := range [][]byte{exact, backing[:len(line)], backing[:len(line):len(line)]} {
				var start messageStartLine
				if err := parseMessageStartLine(input, &start); err != nil {
					t.Fatalf("request start-line parse failed for %q: %v", input, err)
				}
				requireBorrowedURIBytes(t, input, start.method, tc.method, 0)
				if start.status != 0 || len(start.reason) != 0 {
					t.Fatalf("request gained response fields: status %d, reason %q", start.status, start.reason)
				}
				target := start.targetURI()
				if target.scheme() != tc.scheme || !target.isBare() || target.nameAddress != nil {
					t.Fatalf("request target scheme = %q, bare = %t", target.scheme(), target.isBare())
				}
				switch tc.scheme {
				case "sip", "sips":
					if target.sip == nil || string(target.sip.Components().Host) != tc.host {
						t.Fatalf("request target lost the full SIP host %q", tc.host)
					}
				case "tel":
					if target.telephone == nil || len(target.telephone.number) == 0 {
						t.Fatal("request did not retain a telephone subscriber")
					}
				default:
					if target.opaque == nil || !bytes.Equal(target.opaque.content, []byte(tc.target[len(tc.scheme)+1:])) {
						t.Fatal("request did not retain the counted opaque target")
					}
				}
				serialized := make([]byte, len(tc.target))
				n, err := target.write(serialized, SIPURIWriteOptions{})
				if err != nil || n != len(tc.target) || string(serialized) != tc.target {
					t.Fatalf("stored complete target rendered (%d, %v, %q), want %q", n, err, serialized, tc.target)
				}
				if string(exact) != line || string(backing) != line+guard {
					t.Fatal("request parse changed line or adjacent bytes")
				}
			}
		})
	}
}

func TestPrivateMessageStartLineTokenGrammar(t *testing.T) {
	for _, value := range []string{
		"INVITE", "ACK", "OPTIONS", "BYE", "CANCEL", "REGISTER",
		"Team.Sync", "team.sync", "x-.!%*_+`'~0123",
	} {
		t.Run(value, func(t *testing.T) {
			src := []byte(value + ":")
			if !validMessageToken(src[:len(value):len(value)]) {
				t.Fatalf("valid counted token rejected: %q", value)
			}
			if validMessageToken(src) {
				t.Fatal("token recognizer accepted colon as a token byte")
			}
		})
	}
	for _, value := range []string{"", "x y", "x\ty", "x:y", "x/y", "x@b", "x=y", "x,b", "[x]", "É", "x\x00", "x\x7f"} {
		if validMessageToken([]byte(value)) {
			t.Errorf("invalid token accepted: %q", value)
		}
	}
}

func TestPrivateMessageStartLineRejectsMalformedRequests(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"empty counted line", ""},
		{"unrecognized version", "OPTIONS sip:agent@example.net SIP/3.0"},
		{"method contains comma", "X,Example sip:alice@example.net SIP/2.0"},
		{"folded start line", "OPTIONS sip:alice@example.net\r\n SIP/2.0"},
		{"physical CRLF not part of this helper input", "OPTIONS sip:alice@example.net SIP/2.0\r\n"},
		{"missing URI", "OPTIONS SIP/2.0"},
		{"missing version", "OPTIONS sip:alice@example.net"},
		{"embedded NUL", "OPTIONS sip:alice@example.net\x00 SIP/2.0"},
		{"leading space", " OPTIONS sip:alice@example.net SIP/2.0"},
		{"double space before URI", "OPTIONS  sip:alice@example.net SIP/2.0"},
		{"double space before version", "OPTIONS sip:alice@example.net  SIP/2.0"},
		{"tab instead of space after method", "OPTIONS\tsip:alice@example.net SIP/2.0"},
		{"tab instead of space before version", "OPTIONS sip:alice@example.net\tSIP/2.0"},
		{"trailing whitespace after version", "OPTIONS sip:alice@example.net SIP/2.0 "},
		{"extra field after version", "OPTIONS sip:alice@example.net SIP/2.0 extra"},
		{"asterisk target", "OPTIONS * SIP/2.0"},
		{"relative target", "OPTIONS example.net SIP/2.0"},
		{"name-address target", "OPTIONS <sip:alice@example.net> SIP/2.0"},
		{"display name and target", "OPTIONS \"Alice\" <sip:alice@example.net> SIP/2.0"},
		{"invalid SIP target has no opaque fallback", "OPTIONS SIP:alice@ SIP/2.0"},
		{"invalid TEL target has no opaque fallback", "OPTIONS TeL:5550123 SIP/2.0"},
		{"fragment outside absolute target grammar", "OPTIONS x:opaque#fragment SIP/2.0"},
		{"invalid opaque target escape", "OPTIONS x:a%ZZ SIP/2.0"},
		{"invalid absolute URI authority", "OPTIONS https://[office]/a SIP/2.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const guard = "Z\r\nX-Adjacent: untouched"
			backing := []byte(tc.input + guard)
			src := backing[:len(tc.input)]
			var start messageStartLine
			if err := parseMessageStartLine(src, &start); !errors.Is(err, errMessageStartSyntax) {
				t.Fatalf("request parse error = %v, want start-line syntax error", err)
			}
			if string(backing) != tc.input+guard {
				t.Fatal("failed start-line parse changed caller storage")
			}
		})
	}
}

func TestPrivateMessageStartLineStatusReasonAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, input, reason string
		status              int
	}{
		{"supplied reason", "SIP/2.0 486 Line is busy", "Line is busy", 486},
		{"SIP version case", "Sip/2.0 200 Accepted here", "Accepted here", 200},
		{"empty reason", "SIP/2.0 200 ", "", 200},
		{"separator only", "SIP/2.0 200  \t ", "", 200},
		{"interior tab and trailing spaces", "SIP/2.0 200 Good\tto go  ", "Good\tto go  ", 200},
		{"leading horizontal separator", "SIP/2.0 200 \t Good", "Good", 200},
		{"escaped reason spelling retained", "SIP/2.0 200 Accepted%20here", "Accepted%20here", 200},
		{"UTF-8 reason", "SIP/2.0 200 Réussi ✓", "Réussi ✓", 200},
		{"lowest status", "sIp/2.0 100 Trying", "Trying", 100},
		{"highest status", "SIP/2.0 699 Extension response", "Extension response", 699},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exact := make([]byte, len(tc.input))
			copy(exact, tc.input)
			const guard = "\r\nVia: adjacent\r\n"
			backing := []byte(tc.input + guard)
			for _, src := range [][]byte{exact, backing[:len(tc.input):len(tc.input)], backing[:len(tc.input)+2]} {
				status, reason, err := parseMessageStatusLine(src)
				if err != nil || status != tc.status || string(reason) != tc.reason || cap(reason) != len(reason) {
					t.Fatalf("standalone status = (%d, %q, %v) with reason capacity %d, want (%d, %q, nil)", status, reason, err, cap(reason), tc.status, tc.reason)
				}
				if tc.reason != "" {
					requireBorrowedURIBytes(t, src, reason, tc.reason, len(tc.input)-len(tc.reason))
				}
			}

			var start messageStartLine
			if err := parseMessageStartLine(backing[:len(tc.input)], &start); err != nil {
				t.Fatal(err)
			}
			target := start.targetURI()
			if len(start.method) != 0 || target.isBare() || start.status != tc.status || string(start.reason) != tc.reason {
				t.Fatalf("full response start-line fields = method %q, status %d, reason %q, bare target %t",
					start.method, start.status, start.reason, target.isBare())
			}
			if string(exact) != tc.input || string(backing) != tc.input+guard {
				t.Fatal("status parse changed input or adjacent bytes")
			}
		})
	}
}

func TestPrivateMessageStartLineStatusFailureKinds(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        error
	}{
		{"nonnumeric status", "SIP/2.0 abc Unavailable", errMessageStartSyntax},
		{"too few digits", "SIP/2.0 99 Trying", errMessageStartSyntax},
		{"too many digits", "SIP/2.0 2000 Accepted", errMessageStartSyntax},
		{"signed status", "SIP/2.0 +99 Trying", errMessageStartSyntax},
		{"below minimum", "SIP/2.0 099 Trying", errMessageStatusValue},
		{"above maximum", "SIP/2.0 700 Outside range", errMessageStatusValue},
		{"unsupported version", "SIP/3.0 200 Accepted", errMessageStartSyntax},
		{"extra space before status", "SIP/2.0  200 Accepted", errMessageStartSyntax},
		{"missing required space before reason", "SIP/2.0 200", errMessageStartSyntax},
		{"tab not the required space before reason", "SIP/2.0 200\tAccepted", errMessageStartSyntax},
		{"space embedded in status", "SIP/2.0 2 0 Accepted", errMessageStartSyntax},
		{"invalid NUL in reason", "SIP/2.0 200 Good\x00day", errMessageStartSyntax},
		{"invalid DEL in reason", "SIP/2.0 200 Good\x7Fday", errMessageStartSyntax},
		{"invalid vertical tab in reason", "SIP/2.0 200 Good\vday", errMessageStartSyntax},
		{"malformed percent escape in reason", "SIP/2.0 200 Good%QZday", errMessageStartSyntax},
		{"incomplete percent escape in reason", "SIP/2.0 200 Good%2", errMessageStartSyntax},
		{"invalid UTF-8 byte in reason", "SIP/2.0 200 Good\xFFday", errMessageStartSyntax},
		{"truncated UTF-8 in reason", "SIP/2.0 200 Good\xE2\x82", errMessageStartSyntax},
		{"bare line feed", "SIP/2.0 200 Accepted\n", errMessageStartSyntax},
		{"bare carriage return", "SIP/2.0 200 Accepted\r", errMessageStartSyntax},
		{"line break embedded in reason", "SIP/2.0 200 Good\r\n to go", errMessageStartSyntax},
		{"extra empty line outside status", "SIP/2.0 200 Good\r\n\r\n", errMessageStartSyntax},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.input)
			status, reason, err := parseMessageStatusLine(src)
			if !errors.Is(err, tc.want) || status != 0 || len(reason) != 0 {
				t.Fatalf("standalone failure = (%d, %q, %v), want no usable result and %v", status, reason, err, tc.want)
			}
			var dst messageStartLine
			if err := parseMessageStartLine(src, &dst); !errors.Is(err, tc.want) {
				t.Fatalf("full start-line failure = %v, want %v", err, tc.want)
			}
			if string(src) != tc.input {
				t.Fatal("failed parse changed input")
			}
		})
	}
}

func TestPrivateMessageDefaultReasonDoesNotReplaceReceivedText(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{
		{100, "Trying"},
		{200, "OK"},
		{486, "Busy Here"},
		{603, "Decline"},
	} {
		if got := defaultMessageReason(tc.status); got != tc.want {
			t.Errorf("default reason for %d = %q, want %q", tc.status, got, tc.want)
		}
	}
	if fallback := defaultMessageReason(699); fallback == "" {
		t.Fatal("unmapped status has no fallback reason")
	}
	for _, reason := range []string{"Accepted here", ""} {
		input := []byte("SIP/2.0 200 " + reason)
		_, got, err := parseMessageStatusLine(input)
		if err != nil || string(got) != reason {
			t.Errorf("received reason = (%q, %v), want %q, independent of default reason", got, err, reason)
		}
	}
}

func TestPrivateMessageStartLineReuseAndInlineSIPTarget(t *testing.T) {
	var start messageStartLine
	tel := []byte("INVITE tel:+12025550123 SIP/2.0")
	emptyResponse := []byte("SIP/2.0 200 ")
	bareOptions := []byte("OPTIONS sip:agent@example.net SIP/2.0")
	for _, input := range [][]byte{bareOptions, tel, emptyResponse, bareOptions} {
		if err := parseMessageStartLine(input, &start); err != nil {
			t.Fatal(err)
		}
		target := start.targetURI()
		switch {
		case bytes.Equal(input, emptyResponse):
			if start.status != 200 || len(start.reason) != 0 || len(start.method) != 0 || target.isBare() {
				t.Fatal("reused response retained a request field")
			}
		case bytes.Equal(input, tel):
			if start.status != 0 || len(start.reason) != 0 || target.sip != nil || target.telephone == nil {
				t.Fatal("reused telephone request retained an inline SIP target or response field")
			}
		default:
			if start.status != 0 || len(start.reason) != 0 || target.sip == nil || target.telephone != nil ||
				string(target.sip.Components().Host) != "example.net" {
				t.Fatal("reused SIP request retained an alternate target or response field")
			}
		}
	}
	var parseErr error
	var observedHostLen int
	allocs := testing.AllocsPerRun(200, func() {
		parseErr = parseMessageStartLine(bareOptions, &start)
		if parseErr != nil {
			return
		}
		target := start.targetURI()
		if target.sip != nil {
			observedHostLen = len(target.sip.host.text)
		}
	})
	if parseErr != nil || observedHostLen != len("example.net") {
		t.Fatalf("warmed parse = (%v, host length %d)", parseErr, observedHostLen)
	}
	if allocs != 0 {
		t.Fatalf("warmed OPTIONS start-line allocated %v times per run, want zero", allocs)
	}
}
