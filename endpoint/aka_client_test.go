package endpoint

import (
	"bytes"
	"crypto/fips140"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	akaTestUsername = "001010000000001@ims.example.test"
	akaTestRealm    = "ims.example.test"
	akaTestTarget   = "sip:ims.example.test"
	akaTestBranch   = "z9hG4bK-aka-fixture"

	// ETSI TS 135 208 V16.0.0 §4.3.1 Set 1. The fixture nonce encodes
	// RAND || (SQN xor AK) || AMF || MAC-A, as described in RFC 3310 §3.2.
	akaTestKey           = "465b5ce8b199b49faa5f0a2ee238a6bc"
	akaTestOPC           = "cd63cb71954a9f4e48a5994e37a02baf"
	akaTestSQN           = "ff9bb4d0b607"
	akaTestNonce         = "I1U8vpY3qJ0hiuZNrke/NVXzKLQ1d7m5Sp/6w1Tfr7M="
	akaTestExtendedNonce = "I1U8vpY3qJ0hiuZNrke/NVXzKLQ1d7m5Sp/6w1Tfr7NwdWJsaWMtZml4dHVyZQ=="
	akaTestProofV1       = "5eb7f0c454b556d91deb4d10a90ef863"
	akaTestProofV2       = "d647e7488e1faefdbfbeda165863042f"
	akaTestExtendedV2    = "93db2f37485b34035db1632509f81641"
)

func akaTestHex(t *testing.T, data string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(data)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func akaTestSIM(t *testing.T, policy func([6]byte) error) auth.AKACredential {
	t.Helper()
	return auth.AKACredential{
		Realm: akaTestRealm, Username: akaTestUsername, Key: akaTestHex(t, akaTestKey), OPc: akaTestHex(t, akaTestOPC),
		AcceptSequence: policy,
	}
}

func akaTestRequest(t *testing.T, e *Endpoint) *SendContext {
	t.Helper()
	spec := preparationRequest(t)
	spec.Method = preparationMethod(t, []byte("REGISTER"))
	spec.TargetText = []byte(akaTestTarget)
	out := preparationSend(t, e, spec)
	t.Cleanup(out.Release)
	fillLoopRequestVia(t, out)
	if err := out.Message().SetTopViaBranch([]byte(akaTestBranch)); err != nil {
		t.Fatal(err)
	}
	return out
}

func akaTestOffer(algorithm, nonce string) string {
	return fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=%s, opaque="fixture,opaque"`, akaTestRealm, nonce, algorithm)
}

func requireAKAResult(t *testing.T, out *SendContext, role sip.HeaderType, target, nonce, algorithm, proof string) {
	t.Helper()
	message, err := sip.Parse(encodePrepared(t, out.Message()))
	if err != nil {
		t.Fatal(err)
	}
	field := testDigestField(t, message, role)
	testDigestEqual(t, field, map[string]string{
		"username": akaTestUsername, "realm": akaTestRealm, "nonce": nonce, "uri": target, "algorithm": algorithm,
		"opaque": "fixture,opaque", "response": proof,
	})
	if _, present := field.Parameter("qop"); present {
		t.Fatal("no-qop AKA added a qop directive")
	}
	opposite := sip.HeaderProxyAuthorization
	if role == sip.HeaderProxyAuthorization {
		opposite = sip.HeaderAuthorization
	}
	if len(testDigestFields(t, message, opposite)) != 0 {
		t.Fatal("AKA added the opposite-role authorization field")
	}
	via := preparedHeader(t, message, sip.HeaderVia)
	top, ok := via.Via()
	if _, present := top.Branch(); !ok || present {
		t.Fatal("prepared AKA authorization did not keep a valid Via with its branch cleared")
	}
}

// The static wire proofs were calculated separately from the published f2,
// f3 and f4 outputs with standard-library MD5/HMAC. V1 uses the binary RES
// password (RFC 3310 §3.3). V2 uses base64 HMAC-MD5 with RES || IK || CK as the
// key and the password label as the input (RFC 4169 §2.1).
func TestAKABuiltInConformanceProfilesAndVersionPreference(t *testing.T) {
	if fips140.Enabled() {
		t.Skip("native Go FIPS policy disables the legacy AKA profiles")
	}
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	for _, tc := range []struct {
		name      string
		status    int
		offers    []string
		algorithm string
		nonce     string
		proof     string
		role      sip.HeaderType
	}{
		{name: "v1-origin", status: 401, offers: []string{akaTestOffer("AKAv1-MD5", akaTestNonce)}, algorithm: "AKAv1-MD5", nonce: akaTestNonce, proof: akaTestProofV1, role: sip.HeaderAuthorization},
		{name: "v2-proxy", status: 407, offers: []string{akaTestOffer("AKAv2-MD5", akaTestNonce)}, algorithm: "AKAv2-MD5", nonce: akaTestNonce, proof: akaTestProofV2, role: sip.HeaderProxyAuthorization},
		{name: "v2-preferred-after-v1", status: 401, offers: []string{akaTestOffer("AKAv1-MD5", akaTestNonce), akaTestOffer("AKAv2-MD5", akaTestExtendedNonce)}, algorithm: "AKAv2-MD5", nonce: akaTestExtendedNonce, proof: akaTestExtendedV2, role: sip.HeaderAuthorization},
		{name: "v2-preferred-before-v1", status: 401, offers: []string{akaTestOffer("AKAv2-MD5", akaTestExtendedNonce), akaTestOffer("AKAv1-MD5", akaTestNonce)}, algorithm: "AKAv2-MD5", nonce: akaTestExtendedNonce, proof: akaTestExtendedV2, role: sip.HeaderAuthorization},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			wantSQN := [6]byte(akaTestHex(t, akaTestSQN))
			cred := akaTestSIM(t, func(sqn [6]byte) error {
				calls++
				if sqn != wantSQN {
					t.Errorf("sequence policy received %x; want %x", sqn, wantSQN)
				}
				return nil
			})
			client, err := auth.NewAKAClient(cred)
			if err != nil {
				t.Fatal(err)
			}
			clear(cred.Key)
			clear(cred.OPc)
			if !client.Supports(DigestAKAv1MD5) || !client.Supports(DigestAKAv2MD5) || client.Supports(DigestSHA256) {
				t.Fatal("AKA client algorithm availability differs from the enabled profile")
			}
			out := akaTestRequest(t, e)
			before := out.Message()
			renewed, err := out.PrepareAKA(client, testDigestChallenge(t, tc.status, tc.offers...))
			if err != nil || renewed == nil || renewed == out || renewed.Message() != before || out.Message() != before || calls != 1 {
				t.Fatalf("built-in preparation = %v, %v with %d sequence calls; want second owned reference", renewed, err, calls)
			}
			t.Cleanup(renewed.Release)
			requireAKAResult(t, renewed, tc.role, akaTestTarget, tc.nonce, tc.algorithm, tc.proof)
		})
	}
}

func TestAKAAuthenticatesAUTNBeforeSequencePolicy(t *testing.T) {
	if fips140.Enabled() {
		t.Skip("native Go FIPS policy disables the legacy AKA profiles")
	}
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	tampered, err := base64.StdEncoding.DecodeString(akaTestNonce)
	if err != nil {
		t.Fatal(err)
	}
	tampered[len(tampered)-1] ^= 1
	sequenceRejected := errors.New("sequence store refused the network sequence")
	for _, tc := range []struct {
		name      string
		nonce     string
		wantError error
		wantCalls int
	}{
		{name: "tampered-vector", nonce: base64.StdEncoding.EncodeToString(tampered), wantError: ErrInvalidDigestChallenge},
		{name: "short-vector", nonce: base64.StdEncoding.EncodeToString(tampered[:31]), wantError: ErrInvalidDigestChallenge},
		{name: "sequence-rejection", nonce: akaTestNonce, wantError: sequenceRejected, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, err := auth.NewAKAClient(akaTestSIM(t, func([6]byte) error {
				calls++
				return sequenceRejected
			}))
			if err != nil {
				t.Fatal(err)
			}
			out := akaTestRequest(t, e)
			before := encodePrepared(t, out.Message())
			renewed, err := out.PrepareAKA(client, testDigestChallenge(t, 401, akaTestOffer("AKAv1-MD5", tc.nonce)))
			if renewed != nil {
				t.Cleanup(renewed.Release)
			}
			if !errors.Is(err, tc.wantError) || calls != tc.wantCalls || renewed != nil {
				t.Fatalf("refusal = %v, %v with %d sequence calls; want %v and %d calls", renewed, err, calls, tc.wantError, tc.wantCalls)
			}
			if strings.Contains(err.Error(), tc.nonce) || strings.Contains(err.Error(), akaTestKey) ||
				!bytes.Equal(before, encodePrepared(t, out.Message())) {
				t.Fatal("AKA rejection exposed vector data or changed the prepared request")
			}
		})
	}
}

func TestAKAApplicationResponseOwnsInputAndUsesStrictRouteTarget(t *testing.T) {
	if fips140.Enabled() {
		t.Skip("native Go FIPS policy disables the legacy AKA profiles")
	}
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const strict = "sip:strict.ims.example.test"
	const response = "fbcc25a11cdf319d66a28a66c41a5c3b"
	offer := akaTestOffer("AKAv2-MD5", akaTestNonce)
	input := []byte{0xf6, 0, 'd', 0x80}
	calls := 0
	var copiedChallenge sip.Header
	client, err := auth.NewAKAClient(auth.AKACredential{
		Realm: akaTestRealm, Username: akaTestUsername, Data: input,
		Respond: func(args auth.AKAPrepareInput) (string, error) {
			calls++
			if string(args.Method.Token()) != "REGISTER" || !bytes.Equal(args.Credential, []byte{0xf6, 0, 'd', 0x80}) {
				t.Error("AKA callback did not receive the current method and original opaque credential")
			}
			clear(args.Credential)
			copiedChallenge = args.Challenge
			challenge, ok := args.Challenge.Digest()
			if !ok || args.Challenge.Type() != sip.HeaderProxyAuthenticate {
				t.Fatal("AKA callback lost the typed proxy challenge")
			}
			testDigestEqual(t, challenge, map[string]string{
				"realm": akaTestRealm, "nonce": akaTestNonce, "algorithm": "AKAv2-MD5", "opaque": "fixture,opaque",
			})
			template, ok := args.Authorization.Digest()
			if !ok || args.Authorization.Type() != sip.HeaderProxyAuthorization {
				t.Fatal("AKA callback lost the typed proxy authorization template")
			}
			testDigestEqual(t, template, map[string]string{
				"username": akaTestUsername, "realm": akaTestRealm, "nonce": akaTestNonce, "uri": strict,
				"algorithm": "AKAv2-MD5", "opaque": "fixture,opaque", "response": "",
			})
			if _, ok := template.Parameter("qop"); ok {
				t.Error("AKA callback template already had a qop directive")
			}
			return response, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	clear(input)

	for i := range 2 {
		out := akaTestRequest(t, e)
		if err := out.Message().AppendHeader(preparationHeader(t, "Route", []byte("<"+strict+">"))); err != nil {
			t.Fatal(err)
		}
		if destination, err := out.PrepareRequestRoute(RequestRouteOptions{}); err != nil || destination.Host != "strict.ims.example.test" {
			t.Fatalf("prepare strict route = %+v, %v", destination, err)
		}
		source := []byte("SIP/2.0 407 Fixture\r\nProxy-Authenticate: " + offer + "\r\nContent-Length: 0\r\n\r\n")
		challenge, err := sip.Parse(source)
		if err != nil {
			t.Fatal(err)
		}
		renewed, err := out.PrepareAKA(client, challenge)
		if err != nil || renewed == nil || renewed == out || renewed.Message() != out.Message() || calls != i+1 {
			t.Fatalf("callback preparation = %v, %v with %d calls; want renewal number %d", renewed, err, calls, i+1)
		}
		t.Cleanup(renewed.Release)
		requireAKAResult(t, renewed, sip.HeaderProxyAuthorization, strict, akaTestNonce, "AKAv2-MD5", response)
		if target, err := out.Message().RequestTargetText(); err != nil || string(target) != akaTestTarget {
			t.Fatalf("restored Request-URI = %q, %v; want %s", target, err, akaTestTarget)
		}
		if target, err := out.PrepareRequestRoute(RequestRouteOptions{}); err != nil || target.Host != "strict.ims.example.test" {
			t.Fatalf("renewed strict route = %+v, %v", target, err)
		}
		clear(source)
		if !bytes.Equal(copiedChallenge.Value(), []byte(offer)) {
			t.Fatal("AKA callback challenge aliases the received response buffer")
		}
	}
}

func TestAKAApplicationRefusalsPreservePreparedRequest(t *testing.T) {
	if fips140.Enabled() {
		t.Skip("native Go FIPS policy disables the legacy AKA profiles")
	}
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	cause := errors.New("mobile credential provider unavailable")
	for _, tc := range []struct {
		name      string
		offer     string
		response  string
		callback  error
		wantError error
		wantCalls int
	}{
		{name: "callback-error", offer: akaTestOffer("AKAv2-MD5", akaTestNonce), callback: cause, wantError: cause, wantCalls: 1},
		{name: "uppercase-response", offer: akaTestOffer("AKAv2-MD5", akaTestNonce), response: strings.Repeat("A", 32), wantError: ErrInvalidDigestAuthorization, wantCalls: 1},
		{name: "short-response", offer: akaTestOffer("AKAv2-MD5", akaTestNonce), response: strings.Repeat("a", 31), wantError: ErrInvalidDigestAuthorization, wantCalls: 1},
		{name: "invalid-nonce", offer: akaTestOffer("AKAv2-MD5", "invalid.fixture"), wantError: ErrInvalidDigestChallenge},
		{name: "unsupported-qop", offer: akaTestOffer("AKAv2-MD5", akaTestNonce) + `, qop="auth"`, wantError: ErrDigestUnsupportedQOP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, err := auth.NewAKAClient(auth.AKACredential{
				Realm: akaTestRealm, Username: akaTestUsername,
				Respond: func(auth.AKAPrepareInput) (string, error) {
					calls++
					return tc.response, tc.callback
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			out := akaTestRequest(t, e)
			before := encodePrepared(t, out.Message())
			renewed, err := out.PrepareAKA(client, testDigestChallenge(t, 407, tc.offer))
			if renewed != nil {
				t.Cleanup(renewed.Release)
			}
			if !errors.Is(err, tc.wantError) || calls != tc.wantCalls || renewed != nil {
				t.Fatalf("refusal = %v, %v with %d callbacks; want %v and %d callbacks", renewed, err, calls, tc.wantError, tc.wantCalls)
			}
			if !bytes.Equal(before, encodePrepared(t, out.Message())) {
				t.Fatal("refusal changed the prepared request bytes")
			}
		})
	}
}

func TestAKANativeFIPSSuppressesBothProviderProfiles(t *testing.T) {
	if !fips140.Enabled() {
		t.Skip("run with GODEBUG=fips140=only or fips140=on to verify native enforcement")
	}
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	calls := 0
	for _, tc := range []struct {
		name string
		cred auth.AKACredential
	}{
		{name: "built-in", cred: akaTestSIM(t, func([6]byte) error {
			calls++
			return nil
		})},
		{name: "application", cred: auth.AKACredential{
			Realm: akaTestRealm, Username: akaTestUsername, Respond: func(auth.AKAPrepareInput) (string, error) {
				calls++
				return akaTestProofV2, nil
			},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := auth.NewAKAClient(tc.cred)
			if err != nil {
				t.Fatal(err)
			}
			if client.Supports(DigestAKAv1MD5) || client.Supports(DigestAKAv2MD5) {
				t.Fatal("native FIPS still advertises AKA support")
			}
			for _, algorithm := range []string{"AKAv1-MD5", "AKAv2-MD5"} {
				out := akaTestRequest(t, e)
				before := encodePrepared(t, out.Message())
				renewed, err := out.PrepareAKA(client, testDigestChallenge(t, 401, akaTestOffer(algorithm, akaTestNonce)))
				if renewed != nil {
					t.Cleanup(renewed.Release)
				}
				if !errors.Is(err, ErrDigestUnsupportedAlgorithm) || calls != 0 || renewed != nil ||
					!bytes.Equal(before, encodePrepared(t, out.Message())) {
					t.Fatalf("native FIPS %s preparation = %v, %v, %d providers", algorithm, renewed, err, calls)
				}
			}
		})
	}
}

func TestAKAMetadataIsIndependentOfOrdinaryDigestSupport(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const password = "public-fixture-password"
	policy := DigestPolicy{AllowMD5: true, LegacyNoQOP: true}
	ordinary := testDigestClient(t, auth.DigestClientOptions{Policy: policy}, DigestCredential{
		Realm: akaTestRealm, Username: akaTestUsername, Password: []byte(password),
	})
	out := akaTestRequest(t, e)
	before := encodePrepared(t, out.Message())
	empty, err := auth.NewAKAClient()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		algorithm DigestAlgorithm
		token     string
	}{
		{DigestAKAv1MD5, "AKAv1-MD5"},
		{DigestAKAv2MD5, "AKAv2-MD5"},
	} {
		info, exists := tc.algorithm.Info()
		if !exists || info.Token != tc.token || info.Size != 16 || info.HexSize != 32 || policy.Supports(tc.algorithm) {
			t.Fatalf("algorithm metadata = %+v, exists %t; inappropriate ordinary Digest availability", info, exists)
		}
		if empty.Supports(tc.algorithm) || new(auth.AKAClient).Supports(tc.algorithm) {
			t.Errorf("empty AKA client advertised operational support for %s", tc.token)
		}
		renewed, err := out.PrepareDigest(ordinary, testDigestChallenge(t, 401, akaTestOffer(tc.token, akaTestNonce)))
		if renewed != nil {
			t.Cleanup(renewed.Release)
		}
		if !errors.Is(err, ErrDigestUnsupportedAlgorithm) || renewed != nil ||
			!bytes.Equal(before, encodePrepared(t, out.Message())) {
			t.Fatalf("ordinary Digest offered %s = %v, %v", tc.token, renewed, err)
		}
	}
	const nonce = "ordinary-profile-fixture"
	challenge := testDigestChallenge(t, 401, digestOffer(akaTestRealm, nonce, "SHA-256"))
	renewed := testDigestRenew(t, ordinary, out, challenge)
	field := testDigestField(t, renewed.Message(), sip.HeaderAuthorization)
	requireReferenceDigestProof(t, field, DigestSHA256, akaTestUsername, akaTestRealm, password, "REGISTER", akaTestTarget, nonce, false)
}

func TestAKAAuthenticatesAllBuiltInOffersBeforeInvokingAnyProvider(t *testing.T) {
	if fips140.Enabled() {
		t.Skip("native Go FIPS policy disables the legacy AKA profiles")
	}
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	token, err := base64.StdEncoding.DecodeString(akaTestNonce)
	if err != nil {
		t.Fatal(err)
	}
	token[len(token)-1] ^= 1
	invalidNonce := base64.StdEncoding.EncodeToString(token)
	const secondRealm = "other.ims.example.test"
	challenge := testDigestChallenge(t, 401, akaTestOffer("AKAv1-MD5", akaTestNonce),
		fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=AKAv2-MD5`, secondRealm, invalidNonce))

	for _, firstProvider := range []string{"built-in", "application"} {
		t.Run(firstProvider, func(t *testing.T) {
			var calls []string
			second := akaTestSIM(t, func([6]byte) error {
				calls = append(calls, "second sequence policy")
				return nil
			})
			second.Realm = secondRealm
			first := akaTestSIM(t, func([6]byte) error {
				calls = append(calls, "first sequence policy")
				return nil
			})
			if firstProvider == "application" {
				first = auth.AKACredential{
					Realm: akaTestRealm, Username: akaTestUsername,
					Respond: func(auth.AKAPrepareInput) (string, error) {
						calls = append(calls, "first application callback")
						return akaTestProofV1, nil
					},
				}
			}
			client, err := auth.NewAKAClient(first, second)
			if err != nil {
				t.Fatal(err)
			}
			out := akaTestRequest(t, e)
			before := encodePrepared(t, out.Message())
			renewed, err := out.PrepareAKA(client, challenge)
			if renewed != nil {
				t.Cleanup(renewed.Release)
			}
			if !errors.Is(err, ErrInvalidDigestChallenge) || renewed != nil || len(calls) != 0 {
				t.Fatalf("mixed realm challenge = %v, %v with providers %v; want invalid challenge before providers", renewed, err, calls)
			}
			if !bytes.Equal(before, encodePrepared(t, out.Message())) {
				t.Fatal("invalid AUTN in a later realm changed the prepared request bytes")
			}
		})
	}
}

func TestAKASelectsInstalledRealmAmongUnmatchedOffers(t *testing.T) {
	if fips140.Enabled() {
		t.Skip("native Go FIPS policy disables the legacy AKA profiles")
	}
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const missingRealm = "unconfigured.ims.example.test"
	const missing = `Digest realm="` + missingRealm + `", nonce="` + akaTestNonce + `", algorithm=AKAv2-MD5`
	selected := akaTestOffer("AKAv1-MD5", akaTestNonce)
	for _, tc := range []struct {
		name      string
		offers    []string
		wantError error
		prior     bool
	}{
		{name: "unconfigured-first", offers: []string{missing, selected}},
		{name: "unconfigured-last", offers: []string{selected, missing}},
		{name: "no-eligible-realm", offers: []string{missing}, wantError: ErrDigestUnavailableCredentials},
		{name: "unconfigured-prior-proof", offers: []string{selected, missing}, wantError: ErrDigestRejectedCredentials, prior: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, err := auth.NewAKAClient(auth.AKACredential{
				Realm: akaTestRealm, Username: akaTestUsername,
				Respond: func(input auth.AKAPrepareInput) (string, error) {
					calls++
					field, ok := input.Challenge.Digest()
					realm, _ := field.Parameter("realm")
					if !ok || realm != akaTestRealm {
						t.Errorf("provider received challenge realm %q; want its own realm", realm)
					}
					return akaTestProofV1, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			out := akaTestRequest(t, e)
			if tc.prior {
				earlier := serverDigestAuth(t, sip.HeaderProxyAuthorization, missingRealm, "AKAv2-MD5", akaTestTarget, akaTestProofV2, "")
				if err := out.Message().AppendHeader(earlier); err != nil {
					t.Fatal(err)
				}
			}
			before := encodePrepared(t, out.Message())
			renewed, err := out.PrepareAKA(client, testDigestChallenge(t, 407, tc.offers...))
			if renewed != nil {
				t.Cleanup(renewed.Release)
			}
			if tc.wantError != nil {
				if renewed != nil || !errors.Is(err, tc.wantError) || calls != 0 ||
					!bytes.Equal(before, encodePrepared(t, out.Message())) {
					t.Fatalf("no matching realm = %v, %v with %d callbacks; want %v and no mutation", renewed, err, calls, tc.wantError)
				}
				if tc.prior && !errors.Is(err, ErrDigestUnavailableCredentials) {
					t.Fatalf("refusal hid the missing credentials cause: %v", err)
				}
				return
			}
			if err != nil || renewed == nil || calls != 1 {
				t.Fatalf("configured realm beside unconfigured offer = %v, %v with %d callbacks; want one renewal", renewed, err, calls)
			}
			requireAKAResult(t, renewed, sip.HeaderProxyAuthorization, akaTestTarget, akaTestNonce, "AKAv1-MD5", akaTestProofV1)
		})
	}
}

func TestAKAAllowsOnlyOneChangedStaleNonceRenewal(t *testing.T) {
	if fips140.Enabled() {
		t.Skip("native Go FIPS policy disables the legacy AKA profiles")
	}
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	calls := 0
	client, err := auth.NewAKAClient(auth.AKACredential{
		Realm: akaTestRealm, Username: akaTestUsername,
		Respond: func(auth.AKAPrepareInput) (string, error) {
			calls++
			return akaTestProofV2, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := akaTestRequest(t, e)
	token, err := base64.StdEncoding.DecodeString(akaTestNonce)
	if err != nil {
		t.Fatal(err)
	}
	thirdNonce := base64.StdEncoding.EncodeToString(append(token, "later-fixture"...))
	for _, tc := range []struct {
		name      string
		nonce     string
		stale     bool
		wantError error
		wantCalls int
	}{
		{name: "initial", nonce: akaTestNonce, wantCalls: 1},
		{name: "same nonce stale", nonce: akaTestNonce, stale: true, wantError: ErrDigestRejectedCredentials, wantCalls: 1},
		{name: "changed nonce stale", nonce: akaTestExtendedNonce, stale: true, wantCalls: 2},
		{name: "stale allowance exhausted", nonce: thirdNonce, stale: true, wantError: ErrDigestRejectedCredentials, wantCalls: 2},
	} {
		before := encodePrepared(t, out.Message())
		offer := akaTestOffer("AKAv2-MD5", tc.nonce)
		if tc.stale {
			offer += ", stale=true"
		}
		renewed, err := out.PrepareAKA(client, testDigestChallenge(t, 401, offer))
		if renewed != nil {
			t.Cleanup(renewed.Release)
		}
		if calls != tc.wantCalls {
			t.Fatalf("%s provider calls = %d; want %d", tc.name, calls, tc.wantCalls)
		}
		if tc.wantError != nil {
			if renewed != nil || !errors.Is(err, tc.wantError) || !bytes.Equal(before, encodePrepared(t, out.Message())) {
				t.Fatalf("%s preparation = %v, %v; want %v and unchanged message", tc.name, renewed, err, tc.wantError)
			}
			continue
		}
		if err != nil || renewed == nil {
			t.Fatalf("%s preparation = %v, %v; want a renewed request", tc.name, renewed, err)
		}
		requireAKAResult(t, renewed, sip.HeaderAuthorization, akaTestTarget, tc.nonce, "AKAv2-MD5", akaTestProofV2)
	}
}
