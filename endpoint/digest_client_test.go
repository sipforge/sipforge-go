package endpoint

import (
	"bytes"
	"crypto/fips140"
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

func testDigestClient(t *testing.T, options auth.DigestClientOptions, creds ...DigestCredential) *auth.DigestClient {
	t.Helper()
	client, err := auth.NewDigestClient(options)
	if err != nil || client == nil {
		t.Fatalf("new Digest client: %v", err)
	}
	if err := client.SetCredentials(creds); err != nil {
		t.Fatal(err)
	}
	return client
}

func testDigestChallenge(t *testing.T, status int, values ...string) *sip.Message {
	t.Helper()
	name := "WWW-Authenticate"
	if status == 407 {
		name = "Proxy-Authenticate"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "SIP/2.0 %d Fixture\r\n", status)
	for _, value := range values {
		fmt.Fprintf(&b, "%s: %s\r\n", name, value)
	}
	b.WriteString("Content-Length: 0\r\n\r\n")
	msg, err := sip.Parse([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func digestOffer(realm, nonce, algorithm string) string {
	return fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=%s, qop="auth-int, auth"`, realm, nonce, algorithm)
}

func testDigestFields(t *testing.T, m *sip.Message, kind sip.HeaderType) []sip.DigestField {
	t.Helper()
	var fields []sip.DigestField
	for index := range m.HeaderCount() {
		header, _ := m.HeaderAt(index)
		if header.Type() == kind {
			field, ok := header.Digest()
			if !ok {
				t.Fatalf("header %s has a Digest role without parameters", header.Name())
			}
			fields = append(fields, field)
		}
	}
	return fields
}

func testDigestField(t *testing.T, m *sip.Message, kind sip.HeaderType) sip.DigestField {
	t.Helper()
	fields := testDigestFields(t, m, kind)
	if len(fields) != 1 {
		t.Fatalf("message has %d fields of type %d, want one", len(fields), kind)
	}
	return fields[0]
}

func testDigestValue(t *testing.T, field sip.DigestField, name string) string {
	t.Helper()
	value, present := field.Parameter(name)
	if !present {
		t.Errorf("Digest field is missing %q", name)
	}
	return value
}

func testDigestEqual(t *testing.T, field sip.DigestField, want map[string]string) {
	t.Helper()
	for name, value := range want {
		if got := testDigestValue(t, field, name); got != value {
			t.Errorf("Digest field %s = %q; want %q", name, got, value)
		}
	}
}

func testDigestRenew(t *testing.T, client *auth.DigestClient, out *SendContext, challenge MessageView) *SendContext {
	t.Helper()
	renewed, err := out.PrepareDigest(client, challenge)
	if err != nil || renewed == nil || renewed == out || renewed.Message() != out.Message() {
		t.Fatalf("Prepare = %v, %v; want an additional reference to the same prepared message", renewed, err)
	}
	t.Cleanup(renewed.Release)
	return renewed
}

func referenceDigestHex(algorithm DigestAlgorithm, value string) string {
	switch algorithm {
	case DigestMD5:
		sum := md5.Sum([]byte(value))
		return hex.EncodeToString(sum[:])
	case DigestSHA256:
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:])
	case DigestSHA512256:
		sum := sha512.Sum512_256([]byte(value))
		return hex.EncodeToString(sum[:])
	default:
		panic("unknown Digest test algorithm")
	}
}

// Verify the ordinary protocol proof against the independent construction
// in RFC 7616 §§3.4.1–3.4.3 or the explicit RFC 2617 compatibility profile.
func requireReferenceDigestProof(t *testing.T, field sip.DigestField, algorithm DigestAlgorithm, username, realm, password, method, uri, nonce string, legacy bool) {
	t.Helper()
	first := referenceDigestHex(algorithm, strings.Join([]string{username, realm, password}, ":"))
	second := referenceDigestHex(algorithm, method+":"+uri)
	data := []string{first, nonce}
	if !legacy {
		count, cnonce := testDigestValue(t, field, "nc"), testDigestValue(t, field, "cnonce")
		if cnonce == "" || len(count) != 8 {
			t.Fatalf("proof carried nonce %q and count %q", cnonce, count)
		}
		data = append(data, count, cnonce, "auth")
	}
	data = append(data, second)
	want := referenceDigestHex(algorithm, strings.Join(data, ":"))
	testDigestEqual(t, field, map[string]string{
		"username": username, "realm": realm, "nonce": nonce, "uri": uri, "response": want,
	})
}

func TestDigestClientAlgorithmsAndPolicyAreIndependentOfTLS(t *testing.T) {
	modern := DigestPolicy{}
	compat := DigestPolicy{AllowMD5: true}
	for _, tc := range []struct {
		alg       DigestAlgorithm
		token     string
		size      int
		supported bool
		legacy    bool
	}{
		{DigestMD5, "MD5", 16, false, !fips140.Enabled()},
		{DigestSHA256, "SHA-256", 32, true, true},
		{DigestSHA512256, "SHA-512-256", 32, true, true},
	} {
		info, ok := tc.alg.Info()
		if !ok || info.Algorithm != tc.alg || info.Token != tc.token || info.Size != tc.size || info.HexSize != 2*tc.size {
			t.Errorf("metadata for %s: %+v, %t", tc.token, info, ok)
		}
		for _, trial := range []struct {
			policy DigestPolicy
			want   bool
		}{{modern, tc.supported}, {compat, tc.legacy}} {
			got, ok := trial.policy.Lookup(strings.ToLower(tc.token))
			if ok != trial.want || ok && got != tc.alg || trial.policy.Supports(tc.alg) != trial.want {
				t.Errorf("policy %+v lookup %s = %v, %t; want support %t", trial.policy, tc.token, got, ok, trial.want)
			}
		}
	}
	if _, ok := modern.Lookup("SHA-256-sess"); ok {
		t.Error("policy enabled an unsupported session algorithm")
	}
	if _, ok := compat.Lookup("future-hash"); ok {
		t.Error("policy enabled an unknown algorithm")
	}
	if _, ok := DigestAlgorithm(255).Info(); ok {
		t.Error("unknown algorithm had metadata")
	}

	for _, withTLS := range []bool{false, true} {
		t.Run(fmt.Sprintf("TLS-%t", withTLS), func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			if withTLS {
				ca := newSIPTLSAuthority(t, "Digest transport policy test")
				cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
				startEndpointTLSTest(t, e, tcpEndpointTestBind, TLSListenerOptions{Server: TLSServerOptions{
					TLSOptions: sipTLSVersionOptions(tls.VersionTLS13), Certificate: cert,
				}})
			}
			cred := DigestCredential{Realm: "fixture.example.net", Username: "example-user", Password: []byte("public-test-password")}
			client := testDigestClient(t, auth.DigestClientOptions{Policy: compat}, cred)
			for _, alg := range []DigestAlgorithm{DigestSHA256, DigestSHA512256, DigestMD5} {
				info, _ := alg.Info()
				out := routeTestRequest(t, e, "sip:service@example.net", "<sip:edge.example.net;lr>")
				if _, err := out.PrepareRequestRoute(RequestRouteOptions{}); err != nil {
					t.Fatal(err)
				}
				challenge := testDigestChallenge(t, 401, digestOffer(cred.Realm, "fixture-for-"+info.Token, info.Token)+`, opaque="fixture,opaque"`)
				if !compat.Supports(alg) {
					if renewed, err := out.PrepareDigest(client, challenge); renewed != nil || !errors.Is(err, ErrDigestUnsupportedAlgorithm) {
						t.Fatalf("disabled %s preparation = %v, %v", info.Token, renewed, err)
					}
					continue
				}
				field := testDigestField(t, testDigestRenew(t, client, out, challenge).Message(), sip.HeaderAuthorization)
				testDigestEqual(t, field, map[string]string{"algorithm": info.Token, "opaque": "fixture,opaque", "qop": "auth", "nc": "00000001"})
				requireReferenceDigestProof(t, field, alg, cred.Username, cred.Realm, string(cred.Password),
					"OPTIONS", "sip:service@example.net", "fixture-for-"+info.Token, false)
			}
		})
	}
}

func TestDigestClientSelectsUsableRealmAndKeepsFieldRoles(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	specific := []byte("example-specific-password")
	client := testDigestClient(t, auth.DigestClientOptions{Policy: DigestPolicy{AllowMD5: true}},
		DigestCredential{Realm: "*", Username: "fallback", Password: []byte("example-wildcard-password")},
		DigestCredential{Realm: "fixture.realm", Username: "specific", Password: specific},
	)
	clear(specific)
	out := routeTestRequest(t, e, "sip:target.example.net")
	proxy := testDigestChallenge(t, 407, digestOffer("proxy.realm", "proxy-first", "SHA-512-256"))
	testDigestRenew(t, client, out, proxy)
	proxyBefore := testDigestField(t, out.Message(), sip.HeaderProxyAuthorization).Parameters()
	origin := testDigestChallenge(t, 401,
		digestOffer("Fixture.Realm", "ignored-session", "SHA-256-sess"),
		digestOffer("Fixture.Realm", "chosen-sha", "SHA-256"),
		digestOffer("Fixture.Realm", "later-md5", "MD5"),
		digestOffer("other.realm", "other-sha", "SHA-256"),
	)
	testDigestRenew(t, client, out, origin)
	fields := testDigestFields(t, out.Message(), sip.HeaderAuthorization)
	if len(fields) != 2 {
		t.Fatalf("origin credentials = %d, want one for each of two realms", len(fields))
	}
	testDigestEqual(t, fields[0], map[string]string{
		"realm": "Fixture.Realm", "nonce": "chosen-sha", "username": "specific", "algorithm": "SHA-256",
	})
	requireReferenceDigestProof(t, fields[0], DigestSHA256, "specific", "Fixture.Realm",
		"example-specific-password", "OPTIONS", "sip:target.example.net", "chosen-sha", false)
	testDigestEqual(t, fields[1], map[string]string{
		"realm": "other.realm", "nonce": "other-sha", "username": "fallback", "algorithm": "SHA-256",
	})
	proxyAfter := testDigestField(t, out.Message(), sip.HeaderProxyAuthorization)
	if !slices.Equal(proxyBefore, proxyAfter.Parameters()) {
		t.Fatal("origin preparation changed the previously prepared proxy authorization")
	}
}

func TestDigestClientNonceCountsAndDistinctRefusals(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	cred := DigestCredential{Realm: "fixture.realm", Username: "example-user", Password: []byte("public-test-password")}
	client := testDigestClient(t, auth.DigestClientOptions{MaxNonces: 1}, cred)
	challenge := testDigestChallenge(t, 401, digestOffer(cred.Realm, "common-nonce", "SHA-256"))
	for i := 1; i <= 2; i++ {
		out := routeTestRequest(t, e, "sip:target.example.net")
		field := testDigestField(t, testDigestRenew(t, client, out, challenge).Message(), sip.HeaderAuthorization)
		testDigestEqual(t, field, map[string]string{"nc": fmt.Sprintf("%08x", i), "qop": "auth"})
		if got := testDigestValue(t, field, "cnonce"); got == "" {
			t.Fatal("auth proof lacks its client nonce")
		}
	}
	for _, tc := range []struct {
		name  string
		value []string
		want  error
	}{
		{"missing-challenge", nil, ErrDigestMissingChallenge},
		{"unknown-algorithm", []string{digestOffer(cred.Realm, "later-nonce", "SHA-256-sess")}, ErrDigestUnsupportedAlgorithm},
		{"unsupported-qop", []string{`Digest realm="fixture.realm", nonce="later-nonce", algorithm=SHA-256, qop="auth-int"`}, ErrDigestUnsupportedQOP},
		{"missing-credential", []string{digestOffer("unused.realm", "later-nonce", "SHA-256")}, ErrDigestUnavailableCredentials},
		{"nonce-limit", []string{digestOffer(cred.Realm, "different-nonce", "SHA-256")}, ErrEndpointCapacity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := routeTestRequest(t, e, "sip:target.example.net")
			before := string(encodePrepared(t, out.Message()))
			got, err := out.PrepareDigest(client, testDigestChallenge(t, 401, tc.value...))
			if got != nil || !errors.Is(err, tc.want) {
				t.Fatalf("Prepare = %v, %v; want no renewed reference and %v", got, err, tc.want)
			}
			if after := string(encodePrepared(t, out.Message())); after != before {
				t.Fatal("a rejected challenge changed the prepared request")
			}
		})
	}
	out := routeTestRequest(t, e, "sip:target.example.net")
	field := testDigestField(t, testDigestRenew(t, client, out, challenge).Message(), sip.HeaderAuthorization)
	testDigestEqual(t, field, map[string]string{"nc": "00000003"})
}

func TestDigestClientPrecomputedAndLegacyProfiles(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const (
		username = "test-user"
		realm    = "fixture.realm"
		password = "test-password"
		uri      = "sip:target.example.net"
	)
	sha1 := referenceDigestHex(DigestSHA256, username+":"+realm+":"+password)
	options := auth.DigestClientOptions{Policy: DigestPolicy{AllowMD5: true}}
	precomputed := testDigestClient(t, options, DigestCredential{
		Realm: realm, Username: username, HA1: strings.ToUpper(sha1), Algorithm: DigestSHA256,
	})
	out := routeTestRequest(t, e, uri)
	challenge := testDigestChallenge(t, 401, digestOffer(realm, "precomputed", "SHA-256"))
	field := testDigestField(t, testDigestRenew(t, precomputed, out, challenge).Message(), sip.HeaderAuthorization)
	requireReferenceDigestProof(t, field, DigestSHA256, username, realm, password, "OPTIONS", uri, "precomputed", false)
	// Any distinct permitted base algorithm is incompatible with a SHA-256 HA1.
	incompatible := "SHA-512-256"
	if options.Policy.Supports(DigestMD5) {
		incompatible = "MD5"
	}
	wrong := testDigestChallenge(t, 401, digestOffer(realm, "next-nonce", incompatible))
	if renewed, err := routeTestRequest(t, e, uri).PrepareDigest(precomputed, wrong); renewed != nil || !errors.Is(err, ErrDigestUnavailableCredentials) {
		t.Fatalf("incompatible precomputed credential = %v, %v", renewed, err)
	}
	// RFC 8760 makes auth the modern default when an incoming offer omits qop.
	modern := testDigestClient(t, auth.DigestClientOptions{}, DigestCredential{Realm: realm, Username: username, Password: []byte(password)})
	challenge = testDigestChallenge(t, 401, `Digest realm="fixture.realm", nonce="modern-default", algorithm=SHA-256`)
	field = testDigestField(t, testDigestRenew(t, modern, routeTestRequest(t, e, uri), challenge).Message(), sip.HeaderAuthorization)
	testDigestEqual(t, field, map[string]string{"qop": "auth", "nc": "00000001"})
	requireReferenceDigestProof(t, field, DigestSHA256, username, realm, password, "OPTIONS", uri, "modern-default", false)
	if fips140.Enabled() {
		// Native FIPS availability is checked independently by the policy test.
		return
	}
	options.Policy.LegacyNoQOP = true
	legacy := testDigestClient(t, options, DigestCredential{
		Realm: realm, Username: username, HA1: referenceDigestHex(DigestMD5, username+":"+realm+":"+password),
	})
	challenge = testDigestChallenge(t, 401, `Digest realm="fixture.realm", nonce="legacy"`)
	field = testDigestField(t, testDigestRenew(t, legacy, routeTestRequest(t, e, uri), challenge).Message(), sip.HeaderAuthorization)
	for _, omitted := range []string{"algorithm", "qop", "cnonce", "nc"} {
		if _, ok := field.Parameter(omitted); ok {
			t.Errorf("legacy omitted %s was emitted", omitted)
		}
	}
	requireReferenceDigestProof(t, field, DigestMD5, username, realm, password, "OPTIONS", uri, "legacy", true)
}

func TestDigestClientStrictRouteRenewalPreservesRequestAndOwnership(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	const (
		original = "sip:callee.example.net"
		hop      = "sip:strict.example.net:5090"
		strict   = "<" + hop + ">"
		follow   = "<sip:following.example.net;lr>"
		branch   = "z9hG4bK-digest-original"
	)
	cred := DigestCredential{Realm: "fixture.realm", Username: "example-user", Password: []byte("public-test-password")}
	client := testDigestClient(t, auth.DigestClientOptions{}, cred)
	out := routeTestRequest(t, e, original, strict, follow)
	if err := out.Message().AppendHeader(preparationHeader(t, "Via", []byte("SIP/2.0/UDP lower.example.net;branch=z9hG4bK-lower"))); err != nil {
		t.Fatal(err)
	}
	payload := []byte{0, 'd', 0}
	body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Message().SetBody(body); err != nil {
		t.Fatal(err)
	}
	if err := out.Message().SetTopViaBranch([]byte(branch)); err != nil {
		t.Fatal(err)
	}
	first, err := out.PrepareRequestRoute(RequestRouteOptions{})
	if err != nil || first.Host != "strict.example.net" || first.Port != 5090 {
		t.Fatalf("prepare strict route = %+v, %v", first, err)
	}
	requireRequestRouteShape(t, out.Message(), hop, follow, "<"+original+">")
	if wire := encodePrepared(t, out.Message()); !strings.HasPrefix(string(wire), "OPTIONS "+hop+" SIP/2.0\r\n") {
		t.Fatal("challenged request lacks the strict target on wire")
	}
	callID, _ := preparedHeader(t, out.Message(), sip.HeaderCallID).CallID()
	id := string(callID)
	cseq := preparedCSeq(t, out.Message())
	firstTx, err := e.NewClientTransaction(out, nil)
	if err != nil || firstTx == nil {
		t.Fatalf("register original transaction = %v, %v", firstTx, err)
	}
	defer firstTx.Release()
	challenge := testDigestChallenge(t, 401, digestOffer(cred.Realm, "strict-nonce", "SHA-256"))
	renewed := testDigestRenew(t, client, out, challenge)
	out.Release()
	m := renewed.Message()
	if m == nil {
		t.Fatal("releasing original reference invalidated renewed request")
	}
	requireRequestRouteShape(t, m, original, strict, follow)
	field := testDigestField(t, m, sip.HeaderAuthorization)
	requireReferenceDigestProof(t, field, DigestSHA256, cred.Username, cred.Realm, string(cred.Password),
		"OPTIONS", hop, "strict-nonce", false)
	afterCallID, _ := preparedHeader(t, m, sip.HeaderCallID).CallID()
	if string(m.Method().Token()) != "OPTIONS" || string(afterCallID) != id || preparedCSeq(t, m) != cseq {
		t.Fatal("renewing credentials changed the prepared request identity")
	}
	if _, viaHeader, present := m.FindHeaderByName([]byte("Via"), nil, 0); present {
		if via, ok := viaHeader.Via(); ok {
			if old, exists := via.Branch(); exists {
				t.Errorf("renewing credentials retained Via branch %q", old)
			}
		}
	}
	prepared, err := renewed.PrepareRequestRoute(RequestRouteOptions{})
	if err != nil || prepared != first {
		t.Fatalf("repeat strict route = %+v, %v; previous %+v", prepared, err, first)
	}
	requireRequestRouteShape(t, renewed.Message(), hop, follow, "<"+original+">")
	nextTx, err := e.NewClientTransaction(renewed, nil)
	if err != nil || nextTx == nil {
		t.Fatalf("register renewed transaction = %v, %v", nextTx, err)
	}
	defer nextTx.Release()
	if old, new := firstTx.Info().Branch, nextTx.Info().Branch; old != branch || new == old || !strings.HasPrefix(new, transactionBranchCookie) {
		t.Fatalf("Via branches before and after renewal = %q, %q", old, new)
	}
	wire := encodePrepared(t, renewed.Message())
	if !bytes.Contains(wire, []byte(";branch="+nextTx.Info().Branch)) ||
		!bytes.Contains(wire, []byte("Via: SIP/2.0/UDP lower.example.net;branch=z9hG4bK-lower")) ||
		!bytes.HasSuffix(wire, payload) {
		t.Fatal("wire renewal lost a Via branch or altered the counted body")
	}
}

func TestDigestClientStaleRenewalAndRejectionAreAtomic(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	cred := DigestCredential{Realm: "fixture.realm", Username: "example-user", Password: []byte("public-test-password")}
	client := testDigestClient(t, auth.DigestClientOptions{MaxStaleRetries: 1}, cred)
	out := routeTestRequest(t, e, "sip:target.example.net")
	initial := digestOffer(cred.Realm, "first", "SHA-256")
	field := testDigestField(t, testDigestRenew(t, client, out, testDigestChallenge(t, 401, initial)).Message(), sip.HeaderAuthorization)
	testDigestEqual(t, field, map[string]string{"nonce": "first", "nc": "00000001"})
	refused := func(value string) {
		t.Helper()
		wire := string(encodePrepared(t, out.Message()))
		result, err := out.PrepareDigest(client, testDigestChallenge(t, 401, value))
		if result != nil || !errors.Is(err, ErrDigestRejectedCredentials) {
			t.Fatalf("repeated challenge = %v, %v; want a rejected credential", result, err)
		}
		if current := string(encodePrepared(t, out.Message())); current != wire {
			t.Fatal("rejected renewal changed the prepared message")
		}
	}
	refused(initial)
	refused(initial + ", stale=true")
	second := digestOffer(cred.Realm, "replacement", "SHA-256") + ", stale=true"
	field = testDigestField(t, testDigestRenew(t, client, out, testDigestChallenge(t, 401, second)).Message(), sip.HeaderAuthorization)
	testDigestEqual(t, field, map[string]string{"nonce": "replacement", "nc": "00000001"})
	requireReferenceDigestProof(t, field, DigestSHA256, cred.Username, cred.Realm, string(cred.Password),
		"OPTIONS", "sip:target.example.net", "replacement", false)
	refused(digestOffer(cred.Realm, "too-many", "SHA-256") + ", stale=true")
}

func TestDigestClientRejectsChangedNonceWithoutStale(t *testing.T) {
	for _, role := range []struct {
		status int
		kind   sip.HeaderType
	}{
		{401, sip.HeaderAuthorization},
		{407, sip.HeaderProxyAuthorization},
	} {
		for _, flag := range []struct {
			name, suffix string
		}{
			{"omitted", ""},
			{"false", ", stale=false"},
		} {
			t.Run(fmt.Sprintf("%d/stale-%s", role.status, flag.name), func(t *testing.T) {
				e := newEndpointTest(t, Config{})
				t.Cleanup(func() { _ = e.Close() })
				const uri = "sip:target.example.net"
				cred := DigestCredential{Realm: "fixture.realm", Username: "example-user", Password: []byte("public-test-password")}
				client := testDigestClient(t, auth.DigestClientOptions{MaxNonces: 2}, cred)
				out := routeTestRequest(t, e, uri)
				first := testDigestChallenge(t, role.status, digestOffer(cred.Realm, "first", "SHA-256"))
				initial := testDigestField(t, testDigestRenew(t, client, out, first).Message(), role.kind)
				testDigestEqual(t, initial, map[string]string{"nonce": "first", "nc": "00000001"})
				before := encodePrepared(t, out.Message())

				changed := testDigestChallenge(t, role.status, digestOffer(cred.Realm, "changed", "SHA-256")+flag.suffix)
				rejected, err := out.PrepareDigest(client, changed)
				if rejected != nil {
					t.Cleanup(rejected.Release)
				}
				if rejected != nil || !errors.Is(err, ErrDigestRejectedCredentials) {
					t.Fatalf("changed nonce without stale = %v, %v; want rejected credentials", rejected, err)
				}
				if got := encodePrepared(t, out.Message()); !bytes.Equal(got, before) {
					t.Fatal("declined nonce changed the already authenticated request")
				}

				fresh := routeTestRequest(t, e, uri)
				field := testDigestField(t, testDigestRenew(t, client, fresh, changed).Message(), role.kind)
				testDigestEqual(t, field, map[string]string{"nonce": "changed", "nc": "00000001"})
			})
		}
	}
}

func TestDigestClientRejectsMixedOfferWithPreviouslyRejectedRealm(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const (
		realmA = "prior.realm"
		realmB = "new.realm"
		uri    = "sip:target.example.net"
	)
	client := testDigestClient(t, auth.DigestClientOptions{MaxNonces: 2},
		DigestCredential{Realm: realmA, Username: "example-a", Password: []byte("fixture-password-a")},
		DigestCredential{Realm: realmB, Username: "example-b", Password: []byte("fixture-password-b")},
	)
	out := routeTestRequest(t, e, uri)
	first := testDigestChallenge(t, 401, digestOffer(realmA, "first", "SHA-256"))
	testDigestRenew(t, client, out, first)
	before := encodePrepared(t, out.Message())

	// Try the new realm first so an implementation may have already staged
	// the otherwise usable credentials when it discovers the rejected realm.
	usable := digestOffer(realmB, "new", "SHA-256")
	mixed := testDigestChallenge(t, 401, usable, digestOffer(realmA, "first", "SHA-256-sess"))
	rejected, err := out.PrepareDigest(client, mixed)
	if rejected != nil {
		t.Cleanup(rejected.Release)
	}
	if rejected != nil || !errors.Is(err, ErrDigestRejectedCredentials) || !errors.Is(err, ErrDigestUnsupportedAlgorithm) {
		t.Fatalf("mixed challenge with rejected realm = %v, %v; want refusal", rejected, err)
	}
	if after := encodePrepared(t, out.Message()); !bytes.Equal(after, before) {
		t.Fatal("refusal changed the prepared authorization fields")
	}
	fresh := routeTestRequest(t, e, uri)
	renewed := testDigestRenew(t, client, fresh, testDigestChallenge(t, 401, usable))
	field := testDigestField(t, renewed.Message(), sip.HeaderAuthorization)
	testDigestEqual(t, field, map[string]string{"realm": realmB, "nonce": "new", "nc": "00000001"})
}

func TestDigestClientRejectsInvalidUTF8IdentityWithoutChangingCredentials(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const realm = "fixture.realm"
	cred := DigestCredential{Realm: realm, Username: "original-user", Password: []byte("public-test-password")}
	client := testDigestClient(t, auth.DigestClientOptions{}, cred)
	replacement := DigestCredential{Realm: realm, Username: "replacement-user", Password: []byte("replacement-password")}
	for _, invalid := range []DigestCredential{
		{Realm: "other\xff.realm", Username: "valid-user", Password: []byte("fixture")},
		{Realm: "other.realm", Username: "wrong\xc3\x28", Password: []byte("fixture")},
	} {
		if err := client.SetCredentials([]DigestCredential{replacement, invalid}); !errors.Is(err, ErrInvalidDigestCredential) {
			t.Errorf("SetCredentials with invalid UTF-8 = %v", err)
		}
	}
	out := routeTestRequest(t, e, "sip:target.example.net")
	challenge := testDigestChallenge(t, 401, digestOffer(realm, "unchanged", "SHA-256"))
	field := testDigestField(t, testDigestRenew(t, client, out, challenge).Message(), sip.HeaderAuthorization)
	requireReferenceDigestProof(t, field, DigestSHA256, cred.Username, cred.Realm, string(cred.Password),
		"OPTIONS", "sip:target.example.net", "unchanged", false)

	initial := &auth.DigestInitialAuthorization{Realm: "bad\xff.realm", Algorithm: DigestSHA256}
	if configured, err := auth.NewDigestClient(auth.DigestClientOptions{Initial: initial}); configured != nil || !errors.Is(err, ErrInvalidDigestCredential) {
		t.Errorf("client with invalid initial realm = %v, %v", configured, err)
	}
}

func TestDigestClientInitialAuthorizationAndCredentialCopies(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const realm = "fixture.realm"
	cred := DigestCredential{Realm: realm, Username: "local-user", Password: []byte("public-test-password")}
	client := testDigestClient(t, auth.DigestClientOptions{}, cred)
	challenge := testDigestChallenge(t, 401, digestOffer(realm, "first", "SHA-256"))
	testDigestRenew(t, client, routeTestRequest(t, e, "sip:target.example.net"), challenge)
	fresh := routeTestRequest(t, e, "sip:target.example.net")
	if err := fresh.PrepareInitialDigest(client); err != nil {
		t.Fatal(err)
	}
	if _, _, found := fresh.Message().FindHeaderByName([]byte("Authorization"), nil, 0); found {
		t.Fatal("default profile sent an initial authorization following a challenge")
	}

	initial := &auth.DigestInitialAuthorization{Realm: realm, Algorithm: DigestSHA256}
	explicit := testDigestClient(t, auth.DigestClientOptions{Initial: initial}, cred)
	initial.Realm = "changed.invalid"
	fresh = routeTestRequest(t, e, "sip:target.example.net")
	if err := fresh.PrepareInitialDigest(explicit); err != nil {
		t.Fatal(err)
	}
	field := testDigestField(t, fresh.Message(), sip.HeaderAuthorization)
	testDigestEqual(t, field, map[string]string{
		"username": cred.Username, "realm": realm, "uri": "sip:target.example.net", "algorithm": "SHA-256", "response": "",
	})

	copied := client.Clone()
	if copied == nil || copied == client {
		t.Fatal("client clone was not independently allocated")
	}
	if err := client.SetCredentials(nil); err != nil {
		t.Fatal(err)
	}
	field = testDigestField(t, testDigestRenew(t, copied, routeTestRequest(t, e, "sip:target.example.net"), challenge).Message(), sip.HeaderAuthorization)
	testDigestEqual(t, field, map[string]string{"username": cred.Username})

	parentCred := DigestCredential{Realm: realm, Username: "parent-user", Password: []byte("example-parent-password")}
	parent := testDigestClient(t, auth.DigestClientOptions{}, parentCred)
	child := testDigestClient(t, auth.DigestClientOptions{}, cred)
	if err := child.SetParent(parent); err != nil {
		t.Fatal(err)
	}
	if err := parent.SetParent(child); err == nil {
		t.Fatal("client accepted cyclic credential delegation")
	}
	prepare := func(user string) {
		t.Helper()
		m := testDigestRenew(t, child, routeTestRequest(t, e, "sip:target.example.net"), challenge).Message()
		testDigestEqual(t, testDigestField(t, m, sip.HeaderAuthorization), map[string]string{"username": user})
	}
	prepare(parentCred.Username)
	if err := child.SetParent(nil); err != nil {
		t.Fatal(err)
	}
	prepare(cred.Username)
}

func TestDigestClientUsesProjectedSIPSTarget(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const (
		original = "sips:callee.example.net"
		strict   = "<sip:strict.example.net>"
		follow   = "<sip:following.example.net;lr>"
	)
	out := routeTestRequest(t, e, original, strict, follow)
	if _, err := out.PrepareRequestRoute(RequestRouteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := out.Message().EnableSIPSRouteWire(); err != nil {
		t.Fatal(err)
	}
	const used = "sips:strict.example.net"
	if got := string(encodePrepared(t, out.Message())); !strings.HasPrefix(got, "OPTIONS "+used+" SIP/2.0\r\n") {
		t.Fatal("wire projection did not produce the expected secure target")
	}
	cred := DigestCredential{Realm: "fixture.realm", Username: "example-user", Password: []byte("public-test-password")}
	client := testDigestClient(t, auth.DigestClientOptions{}, cred)
	challenge := testDigestChallenge(t, 401, digestOffer(cred.Realm, "projected", "SHA-256"))
	renewed := testDigestRenew(t, client, out, challenge)
	field := testDigestField(t, renewed.Message(), sip.HeaderAuthorization)
	requireReferenceDigestProof(t, field, DigestSHA256, cred.Username, cred.Realm, string(cred.Password),
		"OPTIONS", used, "projected", false)
	requireRequestRouteShape(t, renewed.Message(), original, strict, follow)
}

func TestDigestClientKeepsCaseDistinctProtectionRealmsSeparate(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const (
		realmA = "Chart.Realm"
		realmB = "chart.realm"
	)
	cred := DigestCredential{Realm: "CHART.REALM", Username: "example-user", Password: []byte("public-test-password")}
	client := testDigestClient(t, auth.DigestClientOptions{}, cred)
	challenge := testDigestChallenge(t, 401,
		digestOffer(realmA, "same-server-nonce", "SHA-256"),
		digestOffer(realmB, "same-server-nonce", "SHA-256"),
	)
	var out *SendContext
	for i := 1; i <= 2; i++ {
		out = routeTestRequest(t, e, "sip:target.example.net")
		renewed := testDigestRenew(t, client, out, challenge)
		fields := testDigestFields(t, renewed.Message(), sip.HeaderAuthorization)
		if len(fields) != 2 {
			t.Fatalf("case-distinct realms produced %d fields; want 2", len(fields))
		}
		for index, realm := range []string{realmA, realmB} {
			testDigestEqual(t, fields[index], map[string]string{
				"realm": realm, "username": cred.Username, "nc": fmt.Sprintf("%08x", i),
			})
			requireReferenceDigestProof(t, fields[index], DigestSHA256, cred.Username, realm, string(cred.Password),
				"OPTIONS", "sip:target.example.net", "same-server-nonce", false)
		}
	}
	stale := testDigestChallenge(t, 401, digestOffer(realmA, "replacement", "SHA-256")+", stale=true")
	fields := testDigestFields(t, testDigestRenew(t, client, out, stale).Message(), sip.HeaderAuthorization)
	if len(fields) != 2 {
		t.Fatalf("replacing one realm removed credentials for the other: %d fields", len(fields))
	}
	for _, field := range fields {
		switch got := testDigestValue(t, field, "realm"); got {
		case realmA:
			testDigestEqual(t, field, map[string]string{"nonce": "replacement", "nc": "00000001"})
		case realmB:
			testDigestEqual(t, field, map[string]string{"nonce": "same-server-nonce", "nc": "00000002"})
		default:
			t.Errorf("unexpected realm %q after stale renewal", got)
		}
	}
}

func TestDigestClientConcurrentNonceCountsAreUnique(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	cred := DigestCredential{Realm: "fixture.realm", Username: "example-user", Password: []byte("public-test-password")}
	client := testDigestClient(t, auth.DigestClientOptions{MaxNonces: 1}, cred)
	const count = 12
	type input struct {
		out       *SendContext
		challenge *sip.Message
	}
	var inputs [count]input
	for index := range inputs {
		inputs[index] = input{
			out:       routeTestRequest(t, e, "sip:target.example.net"),
			challenge: testDigestChallenge(t, 401, digestOffer(cred.Realm, "shared", "SHA-256")),
		}
	}
	var group sync.WaitGroup
	type result struct {
		out *SendContext
		err error
	}
	results := make(chan result, count)
	start := make(chan struct{})
	for _, in := range inputs {
		group.Go(func() {
			<-start
			out, err := in.out.PrepareDigest(client, in.challenge)
			results <- result{out, err}
		})
	}
	close(start)
	group.Wait()
	close(results)
	var seen []string
	for result := range results {
		if result.out != nil {
			t.Cleanup(result.out.Release)
		}
		if result.err != nil || result.out == nil {
			t.Errorf("concurrent Prepare = %v, %v", result.out, result.err)
			continue
		}
		field := testDigestField(t, result.out.Message(), sip.HeaderAuthorization)
		seen = append(seen, testDigestValue(t, field, "nc"))
	}
	want := make([]string, 0, count)
	for index := 1; index <= count; index++ {
		want = append(want, fmt.Sprintf("%08x", index))
	}
	slices.Sort(seen)
	if !slices.Equal(seen, want) {
		t.Fatalf("nonce counts = %v; want %v", seen, want)
	}
}
