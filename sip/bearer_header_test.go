package sip_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func requireBearerField(t *testing.T, header sip.Header, kind sip.HeaderType, want sip.BearerField) {
	t.Helper()
	got, present := header.Bearer()
	_, digest := header.Digest()
	if !present || got != want || header.Type() != kind || digest {
		t.Errorf("Bearer header = %+v, present %t, role %v, Digest %t; want %+v in role %v", got, present, header.Type(), digest, want, kind)
	}
}

func TestBearerHeaderConstructsCountedQuotedCredentialsInBothRoles(t *testing.T) {
	field := sip.BearerField{Token: `test-token,"one"\two`, Username: `álîce "fixture"`, Realm: `test realm\west`}
	const value = `Bearer token="test-token,\"one\"\\two", username="álîce \"fixture\"", realm="test realm\\west"`
	for _, tc := range []struct {
		name string
		kind sip.HeaderType
	}{
		{name: "Authorization", kind: sip.HeaderAuthorization},
		{name: "Proxy-Authorization", kind: sip.HeaderProxyAuthorization},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header, err := sip.NewBearerHeader(tc.kind, field)
			if err != nil {
				t.Fatalf("construct named Bearer: %v", err)
			}
			requireBearerField(t, header, tc.kind, field)
			wire := tc.name + ": " + value
			buf := bytes.Repeat([]byte{0xab}, len(wire)+2)
			n, err := header.WriteToBuffer(buf[1 : len(buf)-1 : len(buf)-1])
			if err != nil || n != len(wire) || string(buf[1:len(buf)-1]) != wire || buf[0] != 0xab || buf[len(buf)-1] != 0xab {
				t.Fatalf("counted Bearer wire = %q, n = %d, err = %v; want %q and unchanged bounds", buf[1:len(buf)-1], n, err, wire)
			}
			n, err = header.WriteToBuffer(buf[1 : len(buf)-2 : len(buf)-2])
			if n != 0 || !errors.Is(err, io.ErrShortBuffer) || buf[0] != 0xab || buf[len(buf)-2] != wire[len(wire)-1] || buf[len(buf)-1] != 0xab {
				t.Fatalf("short Bearer write = %d, %v or changed the guarded bytes", n, err)
			}
			name := []byte(strings.ToLower(tc.name))
			input := []byte(value)
			parsed, parsedCount, err := sip.ParseHeaderValue(name, input[:len(input):len(input)])
			if err != nil || parsedCount != len(input) {
				t.Fatalf("parse Bearer = %d, %v", parsedCount, err)
			}
			requireBearerField(t, parsed, tc.kind, field)
			copy := parsed.Clone()
			clear(name)
			clear(input)
			requireBearerField(t, copy, tc.kind, field)
			if string(copy.Value()) != value || !bytes.EqualFold(copy.WireName(), []byte(tc.name)) {
				t.Fatal("cloned Bearer lost the original counted value or name after source reuse")
			}
		})
	}
}

func TestBearerHeaderKeepsChallengesAndOpaqueTokenFormsInOrder(t *testing.T) {
	const bare = "Bearer public.fixture-012_-/~+="
	const escapedExtension = ", escaped=\"before\\\vafter\""
	const origin = "bEaReR ReAlM=\"example.test\", scope=\"sip:voice\", extra=\"one,two\tthree\"" + escapedExtension
	const proxy = "Bearer error=\"invalid_token\", realm=\"proxy.test\", extra=\"four\tfive\"" + escapedExtension
	const named = `bEaReR username="alice", token="public.named", flavor="one,two", realm="example.test"`
	wire := []byte("SIP/2.0 407 Proxy Authentication Required\r\n" +
		"WWW-Authenticate: " + origin + "\r\n" +
		"Proxy-Authenticate: " + proxy + "\r\n" +
		"WWW-Authenticate: Bearer\r\n" +
		"Authorization: " + bare + "\r\n" +
		"Proxy-Authorization: " + bare + "\r\n" +
		"Proxy-Authorization: " + named + "\r\nContent-Length: 0\r\n\r\n")
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	cloned, err := message.Clone()
	if err != nil {
		t.Fatal(err)
	}
	clear(wire)
	verify := func(m *sip.Message) {
		t.Helper()
		if m.HeaderCount() != 7 {
			t.Fatalf("header count = %d; want 7", m.HeaderCount())
		}
		for index, tc := range []struct {
			name, value string
			kind        sip.HeaderType
			field       sip.BearerField
			typed       bool
		}{
			{name: "WWW-Authenticate", value: origin, kind: sip.HeaderWWWAuthenticate, field: sip.BearerField{Realm: "example.test"}, typed: true},
			{name: "Proxy-Authenticate", value: proxy, kind: sip.HeaderProxyAuthenticate, field: sip.BearerField{Realm: "proxy.test"}, typed: true},
			{name: "WWW-Authenticate", value: "Bearer", kind: sip.HeaderWWWAuthenticate, typed: true},
			{name: "Authorization", value: bare},
			{name: "Proxy-Authorization", value: bare},
			{name: "Proxy-Authorization", value: named, kind: sip.HeaderProxyAuthorization, field: sip.BearerField{Token: "public.named", Username: "alice", Realm: "example.test"}, typed: true},
		} {
			row, _ := m.HeaderAt(index)
			if !bytes.EqualFold(row.Name(), []byte(tc.name)) || string(row.Value()) != tc.value {
				t.Errorf("header row %d = %s: %s; want %s: %s", index, row.Name(), row.Value(), tc.name, tc.value)
			}
			if tc.typed {
				requireBearerField(t, row, tc.kind, tc.field)
			} else {
				_, bearer := row.Bearer()
				_, digest := row.Digest()
				if row.Type() != sip.HeaderGeneric || bearer || digest {
					t.Errorf("bare standardized token is not opaque in row %d: role %v, Bearer %t, Digest %t", index, row.Type(), bearer, digest)
				}
			}
		}
	}
	verify(cloned)
	size, err := cloned.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	output := make([]byte, size)
	n, err := cloned.WriteToBuffer(output)
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := sip.Parse(output[:n:n])
	if err != nil {
		t.Fatal(err)
	}
	verify(reparsed)
}

func TestBearerHeaderRejectsInvalidConstructorInputsWithoutEcho(t *testing.T) {
	const token = "public-test-token-must-not-echo"
	for _, tc := range []struct {
		name  string
		kind  sip.HeaderType
		field sip.BearerField
	}{
		{name: "origin challenge", kind: sip.HeaderWWWAuthenticate, field: sip.BearerField{Token: token, Username: "alice", Realm: "example.test"}},
		{name: "proxy challenge", kind: sip.HeaderProxyAuthenticate, field: sip.BearerField{Token: token, Username: "alice", Realm: "example.test"}},
		{name: "missing token", kind: sip.HeaderAuthorization, field: sip.BearerField{Username: "alice", Realm: "example.test"}},
		{name: "missing username", kind: sip.HeaderProxyAuthorization, field: sip.BearerField{Token: token, Realm: "example.test"}},
		{name: "missing realm", kind: sip.HeaderAuthorization, field: sip.BearerField{Token: token, Username: "alice"}},
		{name: "invalid UTF-8", kind: sip.HeaderProxyAuthorization, field: sip.BearerField{Token: token + "\xff", Username: "alice", Realm: "example.test"}},
		{name: "unsafe line break", kind: sip.HeaderAuthorization, field: sip.BearerField{Token: token, Username: "ali\r\nce", Realm: "example.test"}},
		{name: "unsafe control", kind: sip.HeaderProxyAuthorization, field: sip.BearerField{Token: token, Username: "alice", Realm: "example\x7ftest"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := sip.NewBearerHeader(tc.kind, tc.field)
			_, typed := h.Bearer()
			if err == nil || typed {
				t.Fatal("invalid Bearer was accepted")
			}
			if strings.Contains(err.Error(), token) {
				t.Fatal("constructor error exposed the supplied token")
			}
		})
	}
}
