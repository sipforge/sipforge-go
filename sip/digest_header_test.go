package sip_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func requireDigestField(t *testing.T, h sip.Header, want sip.HeaderType) sip.DigestField {
	t.Helper()
	field, ok := h.Digest()
	if !ok || h.Type() != want {
		t.Fatalf("header %s has type %d and Digest %t, want %d", h.WireName(), h.Type(), ok, want)
	}
	return field
}

func requireDigestParameter(t *testing.T, field sip.DigestField, name, want string) {
	t.Helper()
	if got, ok := field.Parameter(name); !ok || got != want {
		t.Errorf("parameter %s = %q, present %t; want %q", name, got, ok, want)
	}
}

func TestDigestHeaderUsesTypedRolesAndCountedCopies(t *testing.T) {
	const challenge = `dIgEsT ReAlM="example.net", DOMAIN="sip:a.example.net sip:b.example.net", NoNcE="server-nonce", opaque="a\"b\\c", StAlE=TrUe, ALGORITHM=SHA-256, QoP="auth,auth-int", flavor="one,two"`
	const proof = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	const credential = `Digest Username="alice", realm="example.net", nonce="server-nonce", uri="sip:callee@example.net", response="` + proof + `", algorithm=SHA-256, cnonce="client-nonce", opaque="tracked", qop=auth, nc=00000001, flavor="one,two"`
	for _, tc := range []struct {
		name        string
		value       string
		kind        sip.HeaderType
		isChallenge bool
	}{
		{"WWW-Authenticate", challenge, sip.HeaderWWWAuthenticate, true},
		{"Proxy-Authenticate", challenge, sip.HeaderProxyAuthenticate, true},
		{"Authorization", credential, sip.HeaderAuthorization, false},
		{"Proxy-Authorization", credential, sip.HeaderProxyAuthorization, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nm := []byte(strings.ToLower(tc.name))
			src := []byte(tc.value)
			h, n, err := sip.ParseHeaderValue(nm[:len(nm):len(nm)], src[:len(src):len(src)])
			if err != nil || n != len(src) {
				t.Fatalf("ParseHeaderValue consumed %d of %d: %v", n, len(src), err)
			}
			clone := h.Clone()
			clear(src)
			clear(nm)
			field := requireDigestField(t, clone, tc.kind)
			requireDigestParameter(t, field, "rEaLm", "example.net")
			requireDigestParameter(t, field, "Nonce", "server-nonce")
			requireDigestParameter(t, field, "Flavor", "one,two")
			requireDigestParameter(t, field, "algorithm", "SHA-256")
			if tc.isChallenge {
				requireDigestParameter(t, field, "domain", "sip:a.example.net sip:b.example.net")
				requireDigestParameter(t, field, "opaque", "a\"b\\c")
				if got := field.QOPOptions(); !slices.Equal(got, []string{"auth", "auth-int"}) {
					t.Errorf("qop offers = %q", got)
				}
				if value, present := field.Stale(); !value || !present {
					t.Errorf("stale = %t, present %t", value, present)
				}
			} else {
				for name, value := range map[string]string{
					"username": "alice", "uri": "sip:callee@example.net", "opaque": "tracked",
					"cnonce": "client-nonce", "response": proof, "qop": "auth", "nc": "00000001",
				} {
					requireDigestParameter(t, field, name, value)
				}
			}

			// Write without depending on an implementation's choice of harmless
			// whitespace or parameter name casing.
			dst := bytes.Repeat([]byte{0xac}, 4096)
			size, err := clone.WriteToBuffer(dst[1 : len(dst)-1 : len(dst)-1])
			if err != nil || size <= 0 {
				t.Fatalf("copied field write = %d, %v", size, err)
			}
			if dst[0] != 0xac || dst[1+size] != 0xac || dst[len(dst)-1] != 0xac {
				t.Fatal("field write changed bytes beyond its count")
			}
			name, value, ok := bytes.Cut(dst[1:1+size], []byte(":"))
			if !ok || !bytes.EqualFold(name, []byte(tc.name)) {
				t.Fatalf("field name = %q", name)
			}
			reparsed := routingHeader(t, string(name), string(bytes.TrimSpace(value)))
			got := requireDigestField(t, reparsed, tc.kind)
			for _, param := range field.Parameters() {
				requireDigestParameter(t, got, param.Name, param.Value)
			}
		})
	}
}

func TestDigestHeaderConstructorQuotesByRole(t *testing.T) {
	const realm = "one,\"two\\three"
	challenge, err := sip.NewDigestHeader(sip.HeaderWWWAuthenticate,
		sip.DigestParameter{Name: "realm", Value: realm},
		sip.DigestParameter{Name: "nonce", Value: "srv"},
		sip.DigestParameter{Name: "opaque", Value: "tracking"},
		sip.DigestParameter{Name: "algorithm", Value: "SHA-256", Quoted: true},
		sip.DigestParameter{Name: "qop", Value: "auth,auth-int"},
		sip.DigestParameter{Name: "stale", Value: "false", Quoted: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := sip.NewDigestHeader(sip.HeaderProxyAuthorization,
		sip.DigestParameter{Name: "username", Value: "fixture"},
		sip.DigestParameter{Name: "realm", Value: realm},
		sip.DigestParameter{Name: "nonce", Value: "srv"},
		sip.DigestParameter{Name: "uri", Value: "sip:target@example.net"},
		sip.DigestParameter{Name: "algorithm", Value: "SHA-256", Quoted: true},
		sip.DigestParameter{Name: "qop", Value: "auth", Quoted: true},
		sip.DigestParameter{Name: "cnonce", Value: "cli"},
		sip.DigestParameter{Name: "nc", Value: "00000001", Quoted: true},
		sip.DigestParameter{Name: "response", Value: strings.Repeat("a", 64)},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		h        sip.Header
		snippets []string
	}{
		{challenge, []string{`realm="one,\"two\\three"`, `nonce="srv"`, `opaque="tracking"`, `algorithm=SHA-256`, `qop="auth,auth-int"`, `stale=false`}},
		{auth, []string{`username="fixture"`, `realm="one,\"two\\three"`, `nonce="srv"`, `uri="sip:target@example.net"`, `algorithm=SHA-256`, `qop=auth`, `cnonce="cli"`, `nc=00000001`, `response="` + strings.Repeat("a", 64) + `"`}},
	} {
		var dst [1024]byte
		n, err := tc.h.WriteToBuffer(dst[:])
		if err != nil {
			t.Fatal(err)
		}
		for _, snippet := range tc.snippets {
			if !strings.Contains(string(dst[:n]), snippet) {
				t.Errorf("wire field %q lacks %q", dst[:n], snippet)
			}
		}
	}
}

func TestDigestHeaderRetainsOrderedRowsAndOpaqueInformation(t *testing.T) {
	const authInfo = `nextnonce="next,nonce", qop=auth`
	const input = "SIP/2.0 401 Unauthorized\r\n" +
		"WWW-Authenticate: Digest realm=\"fixture\", nonce=\"a\", algorithm=SHA-256, qop=\"auth\"\r\n" +
		"WWW-Authenticate: Digest realm=\"fixture\", nonce=\"b\", algorithm=MD5, qop=\"auth\"\r\n" +
		"Proxy-Authenticate: Digest realm=\"proxy\", nonce=\"c\", algorithm=SHA-512-256, qop=\"auth\"\r\n" +
		"Authentication-Info: " + authInfo + "\r\n" +
		"Proxy-Authentication-Info: " + authInfo + "\r\nContent-Length: 0\r\n\r\n"
	msg, err := sip.Parse([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	checked := func(m *sip.Message) {
		t.Helper()
		if got := m.HeaderCount(); got != 6 {
			t.Fatalf("message has %d header rows, want 6", got)
		}
		for i, value := range []string{"SHA-256", "MD5", "SHA-512-256"} {
			h, _ := m.HeaderAt(i)
			kind := sip.HeaderWWWAuthenticate
			if i == 2 {
				kind = sip.HeaderProxyAuthenticate
			}
			requireDigestParameter(t, requireDigestField(t, h, kind), "algorithm", value)
		}
		for i, name := range []string{"Authentication-Info", "Proxy-Authentication-Info"} {
			h, _ := m.HeaderAt(3 + i)
			if _, typed := h.Digest(); typed || h.Type() != sip.HeaderGeneric || string(h.Name()) != name || string(h.Value()) != authInfo {
				t.Errorf("opaque %s field changed: %q, type %d", name, h.Value(), h.Type())
			}
		}
	}
	checked(msg)
	size, err := msg.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, size)
	n, err := msg.WriteToBuffer(wire)
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := sip.Parse(wire[:n:n])
	if err != nil {
		t.Fatal(err)
	}
	checked(reparsed)
}

func TestDigestHeaderRejectsInvalidValuesWithoutReclassifyingOtherSchemes(t *testing.T) {
	for _, fixture := range []string{
		`Digest realm="unclosed, nonce=a`,
		`Digest realm="one", REALM="two"`,
		`Digest realm="one", nonce=`,
	} {
		if _, _, err := sip.ParseHeaderValue([]byte("WWW-Authenticate"), []byte(fixture)); err == nil {
			t.Errorf("invalid Digest field %q was accepted", fixture)
		}
	}
	const other = `Example scheme-extension="one,two"`
	h := routingHeader(t, "Authorization", other)
	if _, typed := h.Digest(); typed || h.Type() != sip.HeaderGeneric || string(h.Value()) != other {
		t.Fatalf("unsupported scheme parsed as %v with Digest %t and value %q", h.Type(), typed, h.Value())
	}
}

func TestDigestHeaderValidatesLowercaseProofAndAlgorithmSize(t *testing.T) {
	const prefix = `Digest username="fixture", realm="fixture", uri="sip:target@example.net", algorithm=`
	for _, tc := range []struct {
		name, algorithm, response, nc string
		valid                         bool
	}{
		{name: "sha-256", algorithm: "SHA-256", response: strings.Repeat("a", 64), nc: "0000000a", valid: true},
		{name: "sha-512-256", algorithm: "sHa-512-256", response: strings.Repeat("1", 64), nc: "00000001", valid: true},
		{name: "md5", algorithm: "MD5", response: strings.Repeat("b", 32), nc: "00000001", valid: true},
		{name: "empty-initial-proof", algorithm: "SHA-256", valid: true},
		{name: "uppercase-response", algorithm: "SHA-256", response: strings.Repeat("F", 64), nc: "00000001"},
		{name: "uppercase-nonce-count", algorithm: "SHA-256", response: strings.Repeat("a", 64), nc: "0000000A"},
		{name: "sha-256-with-md5-size", algorithm: "SHA-256", response: strings.Repeat("a", 32), nc: "00000001"},
		{name: "sha-512-256-with-sha-512-size", algorithm: "SHA-512-256", response: strings.Repeat("a", 128), nc: "00000001"},
		{name: "md5-with-sha-size", algorithm: "MD5", response: strings.Repeat("a", 64), nc: "00000001"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := prefix + tc.algorithm + `, response="` + tc.response + `"`
			if tc.nc != "" {
				value += `, nonce="server", qop=auth, cnonce="client", nc=` + tc.nc
			}
			for _, role := range []struct {
				name string
				kind sip.HeaderType
			}{
				{"Authorization", sip.HeaderAuthorization},
				{"Proxy-Authorization", sip.HeaderProxyAuthorization},
			} {
				h, n, err := sip.ParseHeaderValue([]byte(role.name), []byte(value))
				if !tc.valid {
					if err == nil {
						t.Errorf("%s accepted invalid Digest value %q", role.name, value)
					}
					continue
				}
				if err != nil || n != len(value) {
					t.Fatalf("%s consumed %d of %d: %v", role.name, n, len(value), err)
				}
				field := requireDigestField(t, h, role.kind)
				requireDigestParameter(t, field, "response", tc.response)
				if tc.nc != "" {
					requireDigestParameter(t, field, "nc", tc.nc)
				} else if _, present := field.Parameter("nc"); present {
					t.Error("initial proof unexpectedly has nc")
				}
			}
		})
	}
}
