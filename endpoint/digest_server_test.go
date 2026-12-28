package endpoint

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	serverDigestRealm    = "realm.example.test"
	serverDigestUsername = "fixture-user"
	serverDigestPassword = "public-fixture-password"
	serverDigestNonce    = "fixture-server-nonce"
	serverDigestCNonce   = "fixture-client-nonce"
	serverDigestTarget   = "sip:server@example.test"
)

func testNewDigestServer(t *testing.T, options DigestServerOptions) *DigestServer {
	t.Helper()
	server, err := NewDigestServer(options)
	if err != nil || server == nil {
		t.Fatalf("new Digest server: %v", err)
	}
	return server
}

func serverDigestResponse(t *testing.T, e *Endpoint, code int) *SendContext {
	t.Helper()
	in := transactionIndexReceived(t, e, transactionIndexRequest(
		"OPTIONS", "z9hG4bK-digest-response", "peer.example.test", "from",
		"", "digest-response", 1,
	))
	out, err := e.NewResponse(in, code, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(out.Release)
	return out
}

func serverDigestRequest(t *testing.T, e *Endpoint, headers ...sip.Header) *ReceiveContext {
	t.Helper()
	return serverDigestRequestMethod(t, e, "OPTIONS", headers...)
}

func serverDigestRequestMethod(t *testing.T, e *Endpoint, method string, headers ...sip.Header) *ReceiveContext {
	t.Helper()
	wire := transactionIndexRequest(method, "z9hG4bK-digest-check", "peer.example.test", "from", "", "digest-verify", 2)
	for _, field := range headers {
		headerEnd := len(wire) - len("Content-Length: 0\r\n\r\n")
		wire = slices.Insert(wire, headerEnd, []byte(fmt.Sprintf("%s: %s\r\n", field.WireName(), field.Value()))...)
	}
	return transactionIndexReceived(t, e, wire)
}

func serverDigestAuth(t *testing.T, kind sip.HeaderType, realm, token, uri, proof, qop string) sip.Header {
	t.Helper()
	fields := []sip.DigestParameter{
		{Name: "username", Value: serverDigestUsername}, {Name: "realm", Value: realm},
		{Name: "nonce", Value: serverDigestNonce}, {Name: "uri", Value: uri}, {Name: "response", Value: proof},
	}
	if token != "" {
		fields = append(fields, sip.DigestParameter{Name: "algorithm", Value: token})
	}
	if qop != "" {
		fields = append(fields, sip.DigestParameter{Name: "qop", Value: qop},
			sip.DigestParameter{Name: "nc", Value: "00000001"},
			sip.DigestParameter{Name: "cnonce", Value: serverDigestCNonce})
	}
	field, err := sip.NewDigestHeader(kind, fields...)
	if err != nil {
		t.Fatal(err)
	}
	return field
}

func serverDigestProof(algorithm DigestAlgorithm, password, uri, qop string) string {
	return serverDigestProofForMethod(algorithm, password, "OPTIONS", uri, qop, serverDigestCNonce)
}

func serverDigestProofForMethod(algorithm DigestAlgorithm, password, method, uri, qop, cnonce string) string {
	ha1 := referenceDigestHex(algorithm, serverDigestUsername+":"+serverDigestRealm+":"+password)
	ha2 := referenceDigestHex(algorithm, method+":"+uri)
	if qop == "" {
		return referenceDigestHex(algorithm, ha1+":"+serverDigestNonce+":"+ha2)
	}
	parts := []string{ha1, serverDigestNonce, "00000001", cnonce, qop, ha2}
	return referenceDigestHex(algorithm, strings.Join(parts, ":"))
}

func TestDigestServerChallengeOrderOwnershipAndDefaults(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	policy := DigestPolicy{AllowMD5: true}
	for _, tc := range []struct {
		role   DigestRole
		code   int
		other  int
		kind   sip.HeaderType
		header string
	}{
		{DigestOrigin, 401, 407, sip.HeaderWWWAuthenticate, "WWW-Authenticate"},
		{DigestProxy, 407, 401, sip.HeaderProxyAuthenticate, "Proxy-Authenticate"},
	} {
		t.Run(tc.header, func(t *testing.T) {
			server := testNewDigestServer(t, DigestServerOptions{Role: tc.role, Realm: serverDigestRealm, Policy: policy})
			wrong := serverDigestResponse(t, e, tc.other)
			before := encodePrepared(t, wrong.Message())
			if err := server.AttachChallenge(wrong, DigestChallengeOptions{}); err == nil ||
				!bytes.Equal(encodePrepared(t, wrong.Message()), before) {
				t.Fatalf("wrong role response changed or accepted: %v", err)
			}
			out := serverDigestResponse(t, e, tc.code)
			nonce, opaque := []byte("caller-nonce"), []byte("caller,opaque")
			qop := []string{"auth-int", "auth"}
			err := server.AttachChallenge(out, DigestChallengeOptions{
				Algorithm: DigestSHA512256, Nonce: string(nonce), Opaque: string(opaque), QOP: qop, Stale: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			clear(nonce)
			clear(opaque)
			qop[0], qop[1] = "changed", "changed"
			if err := server.AttachChallenge(out, DigestChallengeOptions{}); err != nil {
				t.Fatal(err)
			}
			wantAlgorithms := []string{"SHA-512-256", "SHA-256"}
			if policy.Supports(DigestMD5) {
				if err := server.AttachChallenge(out, DigestChallengeOptions{Algorithm: DigestMD5}); err != nil {
					t.Fatal(err)
				}
				wantAlgorithms = append(wantAlgorithms, "MD5")
			} else {
				before = encodePrepared(t, out.Message())
				if err := server.AttachChallenge(out, DigestChallengeOptions{Algorithm: DigestMD5}); !errors.Is(err, ErrDigestUnsupportedAlgorithm) ||
					!bytes.Equal(encodePrepared(t, out.Message()), before) {
					t.Fatalf("disabled legacy challenge changed or accepted: %v", err)
				}
			}
			wire := encodePrepared(t, out.Message())
			parsed, err := sip.Parse(wire)
			if err != nil || parsed.StatusCode() != tc.code {
				t.Fatalf("reparsed challenge: %v, %v", parsed, err)
			}
			fields := testDigestFields(t, parsed, tc.kind)
			if len(fields) != len(wantAlgorithms) {
				t.Fatalf("wire fields = %d, want %d", len(fields), len(wantAlgorithms))
			}
			generated := make(map[string]bool)
			for i, field := range fields {
				testDigestEqual(t, field, map[string]string{"realm": serverDigestRealm, "algorithm": wantAlgorithms[i]})
				if i == 0 {
					testDigestEqual(t, field, map[string]string{"nonce": "caller-nonce", "opaque": "caller,opaque"})
					if stale, present := field.Stale(); !stale || !present || !slices.Equal(field.QOPOptions(), []string{"auth-int", "auth"}) {
						t.Fatalf("stale %t present %t qop %q", stale, present, field.QOPOptions())
					}
					continue
				}
				for _, name := range []string{"nonce", "opaque"} {
					value := testDigestValue(t, field, name)
					if value == "" || generated[value] {
						t.Fatalf("default %s must have an independently generated nonempty value", name)
					}
					generated[value] = true
				}
				if got := field.QOPOptions(); !slices.Equal(got, []string{"auth"}) {
					t.Fatalf("default qop offer = %v, want auth", got)
				}
			}
			if err := server.AttachChallenge(out, DigestChallengeOptions{Algorithm: DigestSHA256}); err == nil ||
				!bytes.Equal(encodePrepared(t, out.Message()), wire) {
				t.Fatalf("duplicate algorithm changed or accepted: %v", err)
			}
			generic := serverDigestResponse(t, e, tc.code)
			header, err := sip.NewGenericHeader([]byte(tc.header), []byte(digestOffer(serverDigestRealm, "other-nonce", "sHa-256")))
			if err != nil {
				t.Fatal(err)
			}
			if err := generic.Message().AppendHeader(header); err != nil {
				t.Fatal(err)
			}
			before = encodePrepared(t, generic.Message())
			if err := server.AttachChallenge(generic, DigestChallengeOptions{}); err == nil ||
				!bytes.Equal(encodePrepared(t, generic.Message()), before) {
				t.Fatalf("duplicate algorithm in a generic row changed or accepted: %v", err)
			}
		})
	}
}

func TestDigestServerVerifiesOrdinaryAndLegacyProofs(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	policy := DigestPolicy{AllowMD5: true, LegacyNoQOP: true}
	for _, tc := range []struct {
		name      string
		algorithm DigestAlgorithm
		qop       string
		legacy    bool
		ha1       bool
		omitQOP   bool
	}{
		{name: "sha256-password", algorithm: DigestSHA256, qop: "auth"},
		{name: "sha512256-precomputed", algorithm: DigestSHA512256, qop: "auth", ha1: true},
		{name: "sha256-token-spelling", algorithm: DigestSHA256, qop: "AUTH"},
		{name: "sha256-default-qop", algorithm: DigestSHA256, qop: "auth", omitQOP: true},
		{name: "md5-modern", algorithm: DigestMD5, qop: "auth"},
		{name: "md5-legacy", algorithm: DigestMD5, legacy: true, ha1: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !policy.Supports(tc.algorithm) {
				t.Skip("legacy MD5 is unavailable under the active Go FIPS policy")
			}
			info, _ := tc.algorithm.Info()
			token := info.Token
			if tc.legacy {
				token = ""
			}
			// A proxy can rewrite the request target. Local verification uses
			// the URI carried by the proof and gives that URI to the caller.
			const credentialURI = "sip:public-user@example.test"
			proof := serverDigestProof(tc.algorithm, serverDigestPassword, credentialURI, tc.qop)
			selected := serverDigestAuth(t, sip.HeaderProxyAuthorization, serverDigestRealm, token, credentialURI, proof, tc.qop)
			if tc.omitQOP {
				field, _ := selected.Digest()
				params := slices.DeleteFunc(field.Parameters(), func(p sip.DigestParameter) bool {
					return p.Name == "qop"
				})
				withoutQOP, err := sip.NewDigestHeader(sip.HeaderProxyAuthorization, params...)
				if err != nil {
					t.Fatal(err)
				}
				selected = withoutQOP
			}
			unrelated := serverDigestAuth(t, sip.HeaderAuthorization, serverDigestRealm, token, credentialURI, proof, tc.qop)
			in := serverDigestRequest(t, e, unrelated, selected)
			lookupCalls := 0
			server := testNewDigestServer(t, DigestServerOptions{
				Role: DigestProxy, Realm: serverDigestRealm, Policy: policy,
				Lookup: func(query DigestLookup) (DigestCredential, error) {
					lookupCalls++
					if query.Username != serverDigestUsername || query.Realm != serverDigestRealm || query.Algorithm != tc.algorithm ||
						query.Receive != in || query.Authorization.Type() != sip.HeaderProxyAuthorization ||
						!bytes.Equal(query.Authorization.Value(), selected.Value()) {
						t.Errorf("incorrect lookup inputs: username %q realm %q algorithm %v role %v receive %t",
							query.Username, query.Realm, query.Algorithm, query.Authorization.Type(), query.Receive == in)
					}
					if tc.ha1 {
						algorithm := tc.algorithm
						if tc.legacy {
							algorithm = 0
						}
						ha1 := referenceDigestHex(tc.algorithm, serverDigestUsername+":"+serverDigestRealm+":"+serverDigestPassword)
						return DigestCredential{HA1: strings.ToUpper(ha1), Algorithm: algorithm}, nil
					}
					return DigestCredential{Password: []byte(serverDigestPassword)}, nil
				},
			})
			got, err := server.Verify(in)
			var nonceCount uint32
			var cnonce string
			if !tc.legacy {
				nonceCount, cnonce = 1, serverDigestCNonce
			}
			if err != nil || got.SuggestedStatus != 200 || lookupCalls != 1 || got.Username != serverDigestUsername ||
				got.Realm != serverDigestRealm || got.Algorithm != tc.algorithm || got.URI != credentialURI ||
				got.Nonce != serverDigestNonce || got.CNonce != cnonce || got.NonceCount != nonceCount {
				t.Fatalf("verification = %+v, %v, %d lookup calls", got, err, lookupCalls)
			}
		})
	}
}

func TestDigestServerRefusesBeforeCredentialLookupWithOrWithoutTLS(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("TLS-%t", enabled), func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			if enabled {
				ca := newSIPTLSAuthority(t, "Digest server transport policy test")
				cert := ca.issue(t, 3, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
				startEndpointTLSTest(t, e, tcpEndpointTestBind, TLSListenerOptions{Server: TLSServerOptions{
					TLSOptions: sipTLSVersionOptions(tls.VersionTLS13), Certificate: cert,
				}})
			}
			for _, profile := range []struct {
				role        DigestRole
				kind, other sip.HeaderType
				status      int
			}{
				{DigestOrigin, sip.HeaderAuthorization, sip.HeaderProxyAuthorization, 401},
				{DigestProxy, sip.HeaderProxyAuthorization, sip.HeaderAuthorization, 407},
			} {
				t.Run(fmt.Sprint(profile.status), func(t *testing.T) {
					calls := 0
					server := testNewDigestServer(t, DigestServerOptions{
						Role: profile.role, Realm: serverDigestRealm,
						Lookup: func(DigestLookup) (DigestCredential, error) {
							calls++
							return DigestCredential{Password: []byte(serverDigestPassword)}, nil
						},
					})
					for _, tc := range []struct {
						name             string
						kind             sip.HeaderType
						realm, alg, qop  string
						uri, responseHex string
						want             error
					}{
						{name: "missing", want: ErrDigestNoAuthorization},
						{"other-role", profile.other, serverDigestRealm, "SHA-256", "auth", serverDigestTarget, strings.Repeat("a", 64), ErrDigestNoAuthorization},
						{"different-realm-case", profile.kind, "Realm.example.test", "SHA-256", "auth", serverDigestTarget, strings.Repeat("a", 64), ErrDigestNoAuthorization},
						{"unknown-algorithm", profile.kind, serverDigestRealm, "future-hash", "auth", serverDigestTarget, strings.Repeat("a", 64), ErrDigestUnsupportedAlgorithm},
						{"legacy-disabled", profile.kind, serverDigestRealm, "MD5", "auth", serverDigestTarget, strings.Repeat("a", 32), ErrDigestUnsupportedAlgorithm},
						{"unsupported-qop", profile.kind, serverDigestRealm, "SHA-256", "auth-int", serverDigestTarget, strings.Repeat("a", 64), ErrDigestUnsupportedQOP},
						{"invalid-uri", profile.kind, serverDigestRealm, "SHA-256", "auth", "not-a-request-uri", strings.Repeat("a", 64), ErrInvalidDigestAuthorization},
					} {
						t.Run(tc.name, func(t *testing.T) {
							before := calls
							var rows []sip.Header
							if tc.kind != sip.HeaderInvalid {
								rows = append(rows, serverDigestAuth(t, tc.kind, tc.realm, tc.alg, tc.uri, tc.responseHex, tc.qop))
							}
							got, err := server.Verify(serverDigestRequest(t, e, rows...))
							if !errors.Is(err, tc.want) || got.SuggestedStatus != profile.status || calls != before {
								t.Fatalf("verification = %+v, %v, lookup count delta %d", got, err, calls-before)
							}
						})
					}
					// The modern supported profile stays available with the
					// same options whether a TLS listener was installed.
					proof := serverDigestProof(DigestSHA256, serverDigestPassword, serverDigestTarget, "auth")
					row := serverDigestAuth(t, profile.kind, serverDigestRealm, "SHA-256", serverDigestTarget, proof, "auth")
					in := serverDigestRequest(t, e, row)
					got, err := server.Verify(in)
					if err != nil || got.SuggestedStatus != 200 || calls != 1 {
						t.Fatalf("supported SHA-256 = %+v, %v, %d lookups", got, err, calls)
					}
				})
			}
		})
	}
}

func TestDigestServerReturnsDistinctProofAndAccountOutcomes(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	errDisabled := errors.New("fixture account disabled")
	for _, tc := range []struct {
		name       string
		password   string
		lookup     error
		credential DigestCredential
		want       error
	}{
		{name: "proof-mismatch", password: "another-public-password", want: ErrDigestProofMismatch},
		{name: "disabled-account", lookup: errDisabled, want: errDisabled},
		{name: "different-username", credential: DigestCredential{Username: "another-user"}, want: ErrInvalidDigestCredential},
		{name: "different-realm", credential: DigestCredential{Realm: "another-realm.example.test"}, want: ErrInvalidDigestCredential},
		{name: "wrong-precomputed-algorithm", credential: DigestCredential{
			Algorithm: DigestSHA512256,
			HA1:       referenceDigestHex(DigestSHA512256, serverDigestUsername+":"+serverDigestRealm+":"+serverDigestPassword),
		}, want: ErrInvalidDigestCredential},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := testNewDigestServer(t, DigestServerOptions{
				Realm: serverDigestRealm,
				Lookup: func(DigestLookup) (DigestCredential, error) {
					calls++
					if tc.lookup != nil {
						return DigestCredential{}, tc.lookup
					}
					credential := tc.credential
					if credential.HA1 == "" {
						credential.Password = []byte(serverDigestPassword)
					}
					return credential, nil
				},
			})
			password := tc.password
			if password == "" {
				password = serverDigestPassword
			}
			proof := serverDigestProof(DigestSHA256, password, serverDigestTarget, "auth")
			row := serverDigestAuth(t, sip.HeaderAuthorization, serverDigestRealm, "SHA-256", serverDigestTarget, proof, "auth")
			got, err := server.Verify(serverDigestRequest(t, e, row))
			if !errors.Is(err, tc.want) || got.SuggestedStatus != 403 || calls != 1 {
				t.Fatalf("verification = %+v, %v, %d lookups; want %v", got, err, calls, tc.want)
			}
		})
	}
}

func TestDigestServerDeclinesACKAndCANCEL(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	for _, profile := range []struct {
		name   string
		role   DigestRole
		header sip.HeaderType
		status int
	}{
		{"origin", DigestOrigin, sip.HeaderAuthorization, 401},
		{"proxy", DigestProxy, sip.HeaderProxyAuthorization, 407},
	} {
		for _, method := range []string{"ACK", "CANCEL"} {
			t.Run(profile.name+"/"+method, func(t *testing.T) {
				calls := 0
				server := testNewDigestServer(t, DigestServerOptions{
					Role: profile.role, Realm: serverDigestRealm,
					Lookup: func(DigestLookup) (DigestCredential, error) {
						calls++
						return DigestCredential{Password: []byte(serverDigestPassword)}, nil
					},
				})
				proof := serverDigestProofForMethod(DigestSHA256, serverDigestPassword, method, serverDigestTarget, "auth", serverDigestCNonce)
				row := serverDigestAuth(t, profile.header, serverDigestRealm, "SHA-256", serverDigestTarget, proof, "auth")
				in := serverDigestRequestMethod(t, e, method, row)
				var out *SendContext
				if method == "ACK" {
					// Endpoint.NewResponse already rejects ACK. Exercise the
					// Digest API with a caller-prepared response as well.
					message, err := sip.NewResponse(profile.status, []byte(sip.DefaultReasonPhrase(profile.status)))
					if err != nil {
						t.Fatal(err)
					}
					if err := message.AppendHeader(preparationHeader(t, "CSeq", []byte("2 ACK"))); err != nil {
						t.Fatal(err)
					}
					out = newSendContext(e, message)
				} else {
					var err error
					out, err = e.NewResponse(in, profile.status, "")
					if err != nil {
						t.Fatal(err)
					}
				}
				t.Cleanup(out.Release)
				before := encodePrepared(t, out.Message())
				if err := server.AttachChallenge(out, DigestChallengeOptions{}); !errors.Is(err, ErrInvalidDigestChallenge) {
					t.Errorf("attach challenge = %v, want invalid challenge", err)
				}
				if !bytes.Equal(encodePrepared(t, out.Message()), before) {
					t.Error("challenge rejection changed the prepared response")
				}
				got, err := server.Verify(in)
				if !errors.Is(err, ErrInvalidDigestAuthorization) || got.SuggestedStatus != 0 || calls != 0 {
					t.Errorf("verification = %+v, %v, %d lookups; want invalid authorization with no status or lookup", got, err, calls)
				}
			})
		}
	}
}

func TestDigestServerDistinguishesAbsentFromExplicitEmptyPassword(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	proof := serverDigestProof(DigestSHA256, "", serverDigestTarget, "auth")
	row := serverDigestAuth(t, sip.HeaderAuthorization, serverDigestRealm, "SHA-256", serverDigestTarget, proof, "auth")
	for _, tc := range []struct {
		name       string
		credential DigestCredential
		status     int
		want       error
	}{
		{name: "absent", status: 403, want: ErrInvalidDigestCredential},
		{name: "explicit-empty", credential: DigestCredential{Password: []byte{}}, status: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := testNewDigestServer(t, DigestServerOptions{
				Realm: serverDigestRealm,
				Lookup: func(DigestLookup) (DigestCredential, error) {
					calls++
					return tc.credential, nil
				},
			})
			got, err := server.Verify(serverDigestRequest(t, e, row))
			if !errors.Is(err, tc.want) || got.SuggestedStatus != tc.status || calls != 1 {
				t.Errorf("verification = %+v, %v, %d lookups; want status %d, %v and one lookup", got, err, calls, tc.status, tc.want)
			}
		})
	}
}

func TestDigestServerDeclinesNonASCIICNonceBeforeLookup(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const cnonce = "fixture-client-noncé"
	proof := serverDigestProofForMethod(DigestSHA256, serverDigestPassword, "OPTIONS", serverDigestTarget, "auth", cnonce)
	for _, profile := range []struct {
		name   string
		role   DigestRole
		header sip.HeaderType
		status int
	}{
		{"origin", DigestOrigin, sip.HeaderAuthorization, 401},
		{"proxy", DigestProxy, sip.HeaderProxyAuthorization, 407},
	} {
		t.Run(profile.name, func(t *testing.T) {
			calls := 0
			server := testNewDigestServer(t, DigestServerOptions{
				Realm: serverDigestRealm, Role: profile.role,
				Lookup: func(DigestLookup) (DigestCredential, error) {
					calls++
					return DigestCredential{Password: []byte(serverDigestPassword)}, nil
				},
			})
			row, err := sip.NewDigestHeader(profile.header,
				sip.DigestParameter{Name: "username", Value: serverDigestUsername},
				sip.DigestParameter{Name: "realm", Value: serverDigestRealm},
				sip.DigestParameter{Name: "nonce", Value: serverDigestNonce},
				sip.DigestParameter{Name: "uri", Value: serverDigestTarget},
				sip.DigestParameter{Name: "response", Value: proof},
				sip.DigestParameter{Name: "algorithm", Value: "SHA-256"},
				sip.DigestParameter{Name: "qop", Value: "auth"},
				sip.DigestParameter{Name: "nc", Value: "00000001"},
				sip.DigestParameter{Name: "cnonce", Value: cnonce},
			)
			if err != nil {
				t.Fatal(err)
			}
			got, err := server.Verify(serverDigestRequest(t, e, row))
			if !errors.Is(err, ErrInvalidDigestAuthorization) || got.SuggestedStatus != profile.status || calls != 0 {
				t.Errorf("verification = %+v, %v, %d lookups; want invalid authorization with status %d and no lookup", got, err, calls, profile.status)
			}
		})
	}
}

func TestDigestServerModernRoundTripHasLocalOutcome(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const requestBranch = "z9hG4bK-digest-round-trip"
	var lookupCount int
	var received *ReceiveContext
	server := testNewDigestServer(t, DigestServerOptions{
		Realm: serverDigestRealm,
		Lookup: func(query DigestLookup) (DigestCredential, error) {
			lookupCount++
			if query.Receive != received || query.Authorization.Type() != sip.HeaderAuthorization ||
				query.Realm != serverDigestRealm || query.Username != serverDigestUsername ||
				query.Algorithm != DigestSHA256 {
				t.Errorf("challenge round-trip lookup did not expose the selected credential and live request")
			}
			return DigestCredential{Password: []byte(serverDigestPassword)}, nil
		},
	})
	challenge := serverDigestResponse(t, e, 401)
	if err := server.AttachChallenge(challenge, DigestChallengeOptions{}); err != nil {
		t.Fatal(err)
	}
	challengeMessage, err := sip.Parse(encodePrepared(t, challenge.Message()))
	if err != nil {
		t.Fatal(err)
	}
	challengeField := testDigestField(t, challengeMessage, sip.HeaderWWWAuthenticate)
	if got := challengeField.QOPOptions(); !slices.Equal(got, []string{"auth"}) {
		t.Fatalf("modern server offer has options %q", got)
	}
	nonce := testDigestValue(t, challengeField, "nonce")
	client := testDigestClient(t, auth.DigestClientOptions{}, DigestCredential{
		Realm: serverDigestRealm, Username: serverDigestUsername, Password: []byte(serverDigestPassword),
	})
	out := transactionClientFixture(t, e, serverDigestTarget, requestBranch)
	renewed := testDigestRenew(t, client, out, challengeMessage)
	field := testDigestField(t, renewed.Message(), sip.HeaderAuthorization)
	testDigestEqual(t, field, map[string]string{
		"nonce": nonce, "qop": "auth", "algorithm": "SHA-256", "nc": "00000001",
	})
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	type localOutcome struct {
		verification DigestVerification
		err          error
		lookupCount  int
	}
	outcomes := make(chan localOutcome, 1)
	_, err = e.RegisterModule(Module{Name: "digest-local-verifier", ReceiveRequest: func(in *ReceiveContext) bool {
		received = in
		verification, err := server.Verify(in)
		received = nil
		outcomes <- localOutcome{verification, err, lookupCount}
		return true
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeEndpointUDPTest(t, peer, transport.LocalAddr(), encodePrepared(t, renewed.Message()))
	select {
	case got := <-outcomes:
		if got.err != nil || got.verification.SuggestedStatus != 200 || got.verification.Nonce != nonce ||
			got.verification.URI != serverDigestTarget || got.verification.NonceCount != 1 || got.lookupCount != 1 {
			t.Fatalf("modern round-trip local result = %+v, %v, %d lookup calls", got.verification, got.err, got.lookupCount)
		}
	case <-t.Context().Done():
		t.Fatal("local verification did not finish")
	case <-time.After(endpointTestWait):
		t.Fatal("local verifier did not receive request")
	}
	requireEndpointUDPQuiet(t, peer)
}
