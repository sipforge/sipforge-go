package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	bearerFixtureRealm  = "bearer.example.test"
	bearerFixtureUser   = "fixture-user"
	bearerFixtureToken  = `public.fixture,"quote"\tag`
	bearerFixtureTarget = "sip:registrar.example.test"
)

func bearerInitialRequest(t *testing.T, e *Endpoint, method string) *SendContext {
	t.Helper()
	spec := preparationRequest(t)
	spec.Method = preparationMethod(t, []byte(method))
	spec.TargetText = []byte(bearerFixtureTarget)
	spec.CSeq, spec.HasCSeq = 81, true
	out := preparationSend(t, e, spec)
	t.Cleanup(out.Release)
	fillLoopRequestVia(t, out)
	return out
}

func bearerFixtureCredential() auth.BearerCredential {
	return auth.BearerCredential{
		Token: []byte(bearerFixtureToken), Username: []byte(bearerFixtureUser), Realm: []byte(bearerFixtureRealm),
	}
}

func bearerCredentialFields(m *sip.Message, kind sip.HeaderType) []sip.BearerField {
	var fields []sip.BearerField
	for index := range m.HeaderCount() {
		row, _ := m.HeaderAt(index)
		if bearer, ok := row.Bearer(); ok && row.Type() == kind {
			fields = append(fields, bearer)
		}
	}
	return fields
}

func TestBearerClientInitialREGISTERIsOptInAndOwnsCredentialInput(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	for _, mode := range []string{"zero", "disabled", "enabled"} {
		t.Run(mode, func(t *testing.T) {
			client := new(auth.BearerClient)
			if mode != "zero" {
				input := bearerFixtureCredential()
				var err error
				client, err = auth.NewBearerClient(input, mode == "enabled")
				if err != nil || client == nil {
					t.Fatalf("new Bearer client = %v, %v", client, err)
				}
				clear(input.Token)
				clear(input.Username)
				clear(input.Realm)
			}
			out := bearerInitialRequest(t, e, "REGISTER")
			before := encodePrepared(t, out.Message())
			message := out.Message()
			if err := out.PrepareInitialBearer(client); err != nil || out.Message() != message {
				t.Fatalf("PrepareInitial = %v or transferred the input", err)
			}
			wire := encodePrepared(t, message)
			if mode != "enabled" {
				if !bytes.Equal(wire, before) {
					t.Fatal("default or disabled Bearer changed REGISTER")
				}
				return
			}
			const auth = `Authorization: Bearer token="public.fixture,\"quote\"\\tag", username="fixture-user", realm="bearer.example.test"`
			if !bytes.Contains(wire, []byte("\r\n"+auth+"\r\n")) {
				t.Fatal("opted-in REGISTER did not preserve the installed named authorization values on the wire")
			}
			reparsed, err := sip.Parse(wire)
			if err != nil {
				t.Fatal(err)
			}
			fields := bearerCredentialFields(reparsed, sip.HeaderAuthorization)
			want := sip.BearerField{Token: bearerFixtureToken, Username: bearerFixtureUser, Realm: bearerFixtureRealm}
			if len(fields) != 1 || fields[0] != want || len(bearerCredentialFields(reparsed, sip.HeaderProxyAuthorization)) != 0 ||
				string(reparsed.Method().Token()) != "REGISTER" || preparedCSeq(t, reparsed) != 81 {
				t.Fatal("opted-in REGISTER did not preserve method, CSeq and the sole origin Bearer credential")
			}
		})
	}
}

func TestBearerClientUpdatesOnlyMatchingNamedOriginCredential(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	client, err := auth.NewBearerClient(bearerFixtureCredential(), true)
	if err != nil {
		t.Fatal(err)
	}
	out := bearerInitialRequest(t, e, "REGISTER")
	message := out.Message()
	digest := serverDigestAuth(t, sip.HeaderAuthorization, bearerFixtureRealm, "SHA-256",
		bearerFixtureTarget, strings.Repeat("a", 64), "auth")
	if err := message.AppendHeader(digest); err != nil {
		t.Fatal(err)
	}
	const raw = "Bearer public.standard-token"
	for _, tc := range []struct {
		name, value string
	}{
		{name: "Authorization", value: `Bearer token="previous", username="fixture-user", realm="bearer.example.test"`},
		{name: "Authorization", value: `Bearer token="foreign", username="another", realm="other.example.test"`},
		{name: "Authorization", value: raw},
		{name: "Proxy-Authorization", value: `Bearer token="proxy", username="fixture-user", realm="bearer.example.test"`},
		{name: "X-Fixture", value: "preserved"},
	} {
		if err := message.AppendHeader(preparationHeader(t, tc.name, []byte(tc.value))); err != nil {
			t.Fatal(err)
		}
	}
	genericDuplicate, err := sip.NewGenericHeader([]byte("authorization"),
		[]byte(`Bearer token="previous-generic", username="another", realm="bearer.example.test"`))
	if err != nil {
		t.Fatal(err)
	}
	if err := message.AppendHeader(genericDuplicate); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := out.PrepareInitialBearer(client); err != nil {
			t.Fatalf("preparation %d = %v", i+1, err)
		}
	}
	wire := encodePrepared(t, message)
	reparsed, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	origins := bearerCredentialFields(reparsed, sip.HeaderAuthorization)
	want := map[string]string{bearerFixtureRealm: bearerFixtureToken, "other.example.test": "foreign"}
	if len(origins) != len(want) {
		t.Fatalf("origin named credential count = %d; want %d", len(origins), len(want))
	}
	for _, origin := range origins {
		if want[origin.Realm] != origin.Token {
			t.Errorf("origin credential for %s changed incorrectly", origin.Realm)
		}
		delete(want, origin.Realm)
	}
	proxies := bearerCredentialFields(reparsed, sip.HeaderProxyAuthorization)
	if len(proxies) != 1 || proxies[0].Token != "proxy" {
		t.Fatal("initial Bearer changed the existing proxy credential")
	}
	digestCount := 0
	for index := range reparsed.HeaderCount() {
		header, _ := reparsed.HeaderAt(index)
		if _, ok := header.Digest(); ok && header.Type() == sip.HeaderAuthorization {
			digestCount++
			if !bytes.Equal(header.Value(), digest.Value()) {
				t.Error("initial Bearer edited the existing Digest credential for the same realm")
			}
		}
	}
	if digestCount != 1 {
		t.Fatalf("Digest origin field count = %d; want one preserved field", digestCount)
	}
	if !bytes.Contains(wire, []byte("\r\nAuthorization: "+raw+"\r\n")) ||
		!bytes.Contains(wire, []byte("\r\nX-Fixture: preserved\r\n")) {
		t.Fatal("initial Bearer changed opaque authorization or an unrelated header")
	}

	nonRegister := bearerInitialRequest(t, e, "OPTIONS")
	before := encodePrepared(t, nonRegister.Message())
	if err := nonRegister.PrepareInitialBearer(client); err == nil {
		t.Fatal("opted-in Bearer accepted a non-REGISTER request")
	} else if strings.Contains(err.Error(), bearerFixtureToken) {
		t.Fatal("preparation error exposed the supplied token")
	}
	if !bytes.Equal(before, encodePrepared(t, nonRegister.Message())) {
		t.Fatal("rejected non-REGISTER changed its message")
	}
}

func TestBearerClientInvalidCredentialDoesNotEchoInput(t *testing.T) {
	input := bearerFixtureCredential()
	input.Realm = []byte("invalid\x00realm")
	client, err := auth.NewBearerClient(input, true)
	if client != nil || err == nil {
		t.Fatal("invalid Bearer credential initialized the client")
	}
	if strings.Contains(err.Error(), string(input.Token)) {
		t.Fatal("configuration error exposed the supplied token")
	}
}

func bearerChallengeMessage(t *testing.T, status int, fields ...string) *sip.Message {
	t.Helper()
	wire := fmt.Sprintf("SIP/2.0 %d Fixture\r\n%s\r\nContent-Length: 0\r\n\r\n", status, strings.Join(fields, "\r\n"))
	msg, err := sip.Parse([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func TestBearerOffersDoNotOverrideApplicableDigest(t *testing.T) {
	const (
		digestNonce     = "digest-offer-fixture"
		digestPass      = "public-test-password"
		challengeBearer = `Bearer realm="bearer.example.test", token="public-challenge-token-must-not-echo"`
		challengeToken  = "public-challenge-token-must-not-echo"
	)
	for _, role := range []struct {
		name, challenge, alternate string
		status                     int
		kind, other                sip.HeaderType
	}{
		{name: "origin", challenge: "WWW-Authenticate", alternate: "Proxy-Authenticate", status: 401, kind: sip.HeaderAuthorization, other: sip.HeaderProxyAuthorization},
		{name: "proxy", challenge: "Proxy-Authenticate", alternate: "WWW-Authenticate", status: 407, kind: sip.HeaderProxyAuthorization, other: sip.HeaderAuthorization},
	} {
		t.Run(role.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			client := testDigestClient(t, auth.DigestClientOptions{}, DigestCredential{
				Realm: bearerFixtureRealm, Username: bearerFixtureUser, Password: []byte(digestPass),
			})
			for _, tc := range []struct {
				name string
				rows []string
				want error
			}{
				{name: "applicable-bearer", rows: []string{role.challenge + ": " + challengeBearer}, want: ErrDigestUnsupportedScheme},
				{name: "bearer-with-quoted-htab", rows: []string{role.challenge + ": " + challengeBearer + ", extra=\"first\tsecond\""}, want: ErrDigestUnsupportedScheme},
				{name: "opposite-bearer", rows: []string{role.alternate + ": " + challengeBearer}, want: ErrDigestMissingChallenge},
				{name: "digest-error-keeps-precedence", rows: []string{
					role.challenge + ": " + challengeBearer,
					role.challenge + ": " + digestOffer(bearerFixtureRealm, digestNonce, "SHA-256-sess"),
				}, want: ErrDigestUnsupportedAlgorithm},
				{name: "bearer-before-ordered-digest", rows: []string{
					role.challenge + ": " + challengeBearer,
					role.alternate + ": " + digestOffer(bearerFixtureRealm, "opposite-role", "SHA-256"),
					role.challenge + ": " + digestOffer(bearerFixtureRealm, digestNonce, "SHA-512-256"),
					role.challenge + ": " + digestOffer(bearerFixtureRealm, "later-digest", "SHA-256"),
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					out := routeTestRequest(t, e, bearerFixtureTarget)
					before := encodePrepared(t, out.Message())
					challenge := bearerChallengeMessage(t, role.status, tc.rows...)
					renewed, err := out.PrepareDigest(client, challenge)
					if tc.want != nil {
						if renewed != nil {
							defer renewed.Release()
							t.Error("refusal returned an owned renewal")
						}
						if err == nil || strings.Contains(err.Error(), challengeToken) || !errors.Is(err, tc.want) {
							t.Errorf("refusal did not report %v without exposing the challenge token", tc.want)
						}
						if !bytes.Equal(before, encodePrepared(t, out.Message())) {
							t.Fatal("refusal changed the original prepared request")
						}
						return
					}
					if err != nil || renewed == nil || renewed == out || renewed.Message() != out.Message() {
						t.Fatalf("mixed offers did not yield an additional Digest reference: %v", err)
					}
					defer renewed.Release()
					field := testDigestField(t, renewed.Message(), role.kind)
					requireReferenceDigestProof(t, field, DigestSHA512256, bearerFixtureUser, bearerFixtureRealm,
						digestPass, "OPTIONS", bearerFixtureTarget, digestNonce, false)
					testDigestEqual(t, field, map[string]string{"algorithm": "SHA-512-256", "nc": "00000001"})
					if len(testDigestFields(t, renewed.Message(), role.other)) != 0 ||
						len(bearerCredentialFields(renewed.Message(), role.kind)) != 0 {
						t.Fatal("mixed offers generated wrong-role or Bearer authorization")
					}
				})
			}
		})
	}
}

func TestBearerCredentialReplacementOnDigestRenewalIsScopedAndAtomic(t *testing.T) {
	const (
		offer      = `Bearer realm="bearer.example.test"`
		nonce      = "mixed-renewal-nonce"
		password   = "public-test-password"
		matching   = `Bearer token="previous-selected", username="fixture-user", realm="bearer.example.test"`
		duplicate  = `Bearer token="previous-generic", username="fixture-user", realm="bearer.example.test"`
		namedOther = `Bearer token="other-realm", username="fixture-user", realm="Bearer.Example.Test"`
		opaque     = "Bearer public.fixture-opaque"
	)
	for _, tc := range []struct {
		name, challenge, authorization, other string
		status                                int
		kind                                  sip.HeaderType
	}{
		{name: "origin", challenge: "WWW-Authenticate", authorization: "Authorization", other: "Proxy-Authorization", status: 401, kind: sip.HeaderAuthorization},
		{name: "proxy", challenge: "Proxy-Authenticate", authorization: "Proxy-Authorization", other: "Authorization", status: 407, kind: sip.HeaderProxyAuthorization},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			client := testDigestClient(t, auth.DigestClientOptions{}, DigestCredential{
				Realm: bearerFixtureRealm, Username: bearerFixtureUser, Password: []byte(password),
			})
			out := routeTestRequest(t, e, bearerFixtureTarget)
			for _, row := range []struct{ name, value string }{
				{tc.authorization, matching},
				{tc.authorization, namedOther},
				{tc.authorization, opaque},
				{tc.other, matching},
				{"X-Fixture", "retained"},
			} {
				if err := out.Message().AppendHeader(preparationHeader(t, row.name, []byte(row.value))); err != nil {
					t.Fatal(err)
				}
			}
			generic, err := sip.NewGenericHeader([]byte(tc.authorization), []byte(duplicate))
			if err != nil {
				t.Fatal(err)
			}
			if err := out.Message().AppendHeader(generic); err != nil {
				t.Fatal(err)
			}
			before := encodePrepared(t, out.Message())
			refused := bearerChallengeMessage(t, tc.status,
				tc.challenge+": "+offer,
				tc.challenge+": "+digestOffer(bearerFixtureRealm, nonce, "SHA-256-sess"),
			)
			renewed, err := out.PrepareDigest(client, refused)
			if renewed != nil {
				t.Cleanup(renewed.Release)
			}
			if renewed != nil || !errors.Is(err, ErrDigestUnsupportedAlgorithm) || !bytes.Equal(before, encodePrepared(t, out.Message())) {
				t.Fatal("refusing the mixed renewal did not preserve the prepared wire bytes")
			}

			accepted := bearerChallengeMessage(t, tc.status,
				tc.challenge+": "+offer,
				tc.challenge+": "+digestOffer(bearerFixtureRealm, nonce, "SHA-256"),
			)
			prepared := testDigestRenew(t, client, out, accepted)
			wire := encodePrepared(t, prepared.Message())
			for _, row := range []string{
				tc.authorization + ": " + namedOther,
				tc.authorization + ": " + opaque,
				tc.other + ": " + matching,
				"X-Fixture: retained",
			} {
				if !bytes.Contains(wire, []byte("\r\n"+row+"\r\n")) {
					name, _, _ := strings.Cut(row, ":")
					t.Errorf("renewal removed an unrelated %s field", name)
				}
			}
			for _, value := range []string{matching, duplicate} {
				if bytes.Contains(wire, []byte("\r\n"+tc.authorization+": "+value+"\r\n")) {
					t.Error("renewal retained a selected-role, same-realm named Bearer row")
				}
			}
			reparsed, err := sip.Parse(wire)
			if err != nil {
				t.Fatal(err)
			}
			remaining := bearerCredentialFields(reparsed, tc.kind)
			if len(remaining) != 1 || remaining[0].Realm != "Bearer.Example.Test" {
				t.Errorf("renewal retained %d named Bearer rows in selected role; want only the different exact realm", len(remaining))
			}
			var fields []sip.DigestField
			for index := range reparsed.HeaderCount() {
				header, _ := reparsed.HeaderAt(index)
				if digest, ok := header.Digest(); ok && header.Type() == tc.kind {
					fields = append(fields, digest)
				}
			}
			if len(fields) != 1 {
				t.Fatalf("renewal emitted %d Digest credentials; want one in the selected role", len(fields))
			}
			requireReferenceDigestProof(t, fields[0], DigestSHA256, bearerFixtureUser, bearerFixtureRealm,
				password, "OPTIONS", bearerFixtureTarget, nonce, false)
		})
	}
}

func TestBearerAuthorizationDoesNotOverrideDigestServerVerification(t *testing.T) {
	for _, tc := range []struct {
		name    string
		role    DigestRole
		kind    sip.HeaderType
		missing int
	}{
		{name: "origin", role: DigestOrigin, kind: sip.HeaderAuthorization, missing: 401},
		{name: "proxy", role: DigestProxy, kind: sip.HeaderProxyAuthorization, missing: 407},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			lookups := 0
			server := testNewDigestServer(t, DigestServerOptions{
				Role: tc.role, Realm: serverDigestRealm,
				Lookup: func(DigestLookup) (DigestCredential, error) {
					lookups++
					return DigestCredential{Password: []byte(serverDigestPassword)}, nil
				},
			})
			bearer, err := sip.NewBearerHeader(tc.kind, sip.BearerField{
				Token: "public-fixture", Username: serverDigestUsername, Realm: serverDigestRealm,
			})
			if err != nil {
				t.Fatal(err)
			}
			onlyBearer := serverDigestRequest(t, e, bearer)
			got, err := server.Verify(onlyBearer)
			if !errors.Is(err, ErrDigestNoAuthorization) || got.SuggestedStatus != tc.missing || lookups != 0 {
				t.Fatalf("Bearer-only verification = status %d, error %v and %d lookups", got.SuggestedStatus, err, lookups)
			}
			digest := serverDigestAuth(t, tc.kind, serverDigestRealm, "SHA-256", serverDigestTarget,
				serverDigestProof(DigestSHA256, serverDigestPassword, serverDigestTarget, "auth"), "auth")
			got, err = server.Verify(serverDigestRequest(t, e, bearer, digest))
			if err != nil || got.SuggestedStatus != 200 || lookups != 1 {
				t.Fatalf("mixed verification = status %d, error %v and %d lookups", got.SuggestedStatus, err, lookups)
			}
		})
	}
}
