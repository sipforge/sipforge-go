package event

import (
	"bytes"
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

func TestPublicationDigestPreservesRoutedRetry(t *testing.T) {
	for _, tc := range []struct {
		name        string
		route       string
		hidden      bool
		reply       string
		challenge   string
		credentials sip.HeaderType
	}{
		{"strict origin", "<sip:strict@hop.example.test>", false, "401 Unauthorized", "WWW-Authenticate", sip.HeaderAuthorization},
		{"hidden proxy", "<sip:hidden@hop.example.test;lr;hide>", true, "407 Proxy Authentication Required", "Proxy-Authenticate", sip.HeaderProxyAuthorization},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route, _, err := sip.ParseHeaderValue([]byte("Route"), []byte(tc.route))
			if err != nil {
				t.Fatal(err)
			}
			client := newTestPublicationRequestClient(t, PublicationOptions{
				Expires: 89, HasExpires: true, Routes: []sip.Header{route},
			})
			own := client.DigestClient()
			parent := new(auth.DigestClient)
			if own == nil || own == parent {
				t.Fatalf("invalid own Digest session: %p", own)
			}
			if err := client.SetDigestParent(parent); err != nil {
				t.Fatal(err)
			}
			if err := parent.SetCredentials([]auth.DigestCredential{
				{Realm: "publication.test", Username: "delegated", Password: []byte("fixture-secret")},
			}); err != nil {
				t.Fatal(err)
			}
			if client.DigestClient() != own {
				t.Fatal("delegation replaced the publication's own Digest session")
			}

			draft := prepareTestPublication(t, client, PublicationModify)
			content := []byte("<presence/>")
			body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("pidf+xml")}, content)
			if err != nil {
				t.Fatal(err)
			}
			if err := draft.Message().SetBody(body); err != nil {
				t.Fatal(err)
			}
			const tag = "live-opaque-tag"
			if err := appendPublicationCondition(draft.Message(), []byte(tag)); err != nil {
				t.Fatal(err)
			}
			if err := draft.Message().SetTopViaBranch([]byte("z9hG4bK-previous")); err != nil {
				t.Fatal(err)
			}
			opts := sipforge.RequestRouteOptions{EnableHiddenRoutes: tc.hidden}
			hop, err := draft.out.PrepareRequestRoute(opts)
			if err != nil {
				t.Fatal(err)
			}
			if err := draft.Message().EnableSIPSRouteWire(); err != nil {
				t.Fatal(err)
			}
			wire, err := draft.Message().RequestRoutingWire()
			if err != nil {
				t.Fatal(err)
			}
			uri, err := draft.Message().RequestTargetText()
			if err != nil {
				t.Fatal(err)
			}
			challenge := testPublicationDigestChallenge(t, tc.reply, tc.challenge)
			retry, err := client.preparePublicationDigest(draft, challenge.ReadOnlyView())
			if err != nil {
				t.Fatal(err)
			}
			defer retry.Release()
			if retry.out == draft.out || retry.cseq != draft.cseq+1 {
				t.Fatalf("retry reference or sequence invalid: previous=%d, retry=%d", draft.cseq, retry.cseq)
			}
			if err := checkPublicationIdentity(retry, retry.Message()); err != nil {
				t.Fatal(err)
			}
			_, via, _ := retry.Message().FindHeaderByType(sip.HeaderVia, 0)
			if header, ok := via.Via(); ok {
				if branch, exists := header.Branch(); exists {
					t.Fatalf("retry retained the previous branch %q", branch)
				}
			}
			requirePreparedPublishValues(t, retry, "SIP-If-Match", tag)
			requirePreparedPublishValues(t, retry, "Expires", "89")
			if actual := retry.Message().Body().Bytes(); !bytes.Equal(actual, content) {
				t.Fatalf("retry body = %q, want %q", actual, content)
			}
			requirePublicationDigestField(t, retry, tc.credentials, "delegated", string(uri))
			retriedHop, err := retry.out.PrepareRequestRoute(opts)
			if err != nil {
				t.Fatal(err)
			}
			if err := retry.Message().EnableSIPSRouteWire(); err != nil {
				t.Fatal(err)
			}
			if retriedHop.Host != hop.Host || !samePublicationRouting(retry.Message(), wire) {
				t.Fatalf("retry routed through %q, previously %q, or changed the wire target and route", retriedHop.Host, hop.Host)
			}
		})
	}
}

func TestPublicationDigestClearsDelegationAndRejectsUnusableContinuation(t *testing.T) {
	client := newTestPublicationRequestClient(t, PublicationOptions{})
	session := client.DigestClient()
	if err := client.SetDigestParent(session); err == nil {
		t.Fatal("self delegation was accepted")
	}
	if err := session.SetCredentials([]auth.DigestCredential{
		{Realm: "publication.test", Username: "local", Password: []byte("local-fixture-secret")},
	}); err != nil {
		t.Fatal(err)
	}
	if err := client.SetDigestParent(new(auth.DigestClient)); err != nil {
		t.Fatal(err)
	}
	challenge := testPublicationDigestChallenge(t, "401 Unauthorized", "WWW-Authenticate")
	request := prepareTestPublication(t, client, PublicationInitial)
	if retry, err := client.preparePublicationDigest(request, challenge.ReadOnlyView()); !errors.Is(err, auth.ErrDigestUnavailableCredentials) || retry != nil {
		t.Fatalf("credential-less delegated retry = %v, %v", retry, err)
	}
	if err := client.SetDigestParent(nil); err != nil {
		t.Fatal(err)
	}
	if client.DigestClient() != session {
		t.Fatal("detaching replaced the publication's own Digest session")
	}
	retry, err := client.preparePublicationDigest(request, challenge.ReadOnlyView())
	if err != nil {
		t.Fatal(err)
	}
	defer retry.Release()
	requirePublicationDigestField(t, retry, sip.HeaderAuthorization, "local", "sip:resource@example.test")
	requirePreparedPublishValues(t, retry, "SIP-If-Match")

	exhausted := prepareTestPublication(t, client, PublicationInitial)
	exhausted.cseq = math.MaxInt32
	index, _, _ := exhausted.Message().FindHeaderByType(sip.HeaderCSeq, 0)
	sequence, _, err := sip.ParseHeaderValue([]byte("CSeq"), []byte(strconv.Itoa(math.MaxInt32)+" PUBLISH"))
	if err != nil {
		t.Fatal(err)
	}
	if err := exhausted.Message().ReplaceHeader(index, sequence); err != nil {
		t.Fatal(err)
	}
	if retry, err := client.preparePublicationDigest(exhausted, challenge.ReadOnlyView()); !errors.Is(err, ErrInvalidPublication) || retry != nil {
		t.Fatalf("exhausted CSeq retry = %v, %v", retry, err)
	}
	if _, _, found := exhausted.Message().FindHeaderByType(sip.HeaderAuthorization, 0); found {
		t.Fatal("exhausted CSeq changed the prepared request")
	}
}

func testPublicationDigestChallenge(t *testing.T, status, field string) *sip.Message {
	t.Helper()
	message, err := sip.Parse([]byte("SIP/2.0 " + status + "\r\n" + field +
		`: Digest realm="publication.test", nonce="fixture-nonce", algorithm=SHA-256, qop="auth"` + "\r\nContent-Length: 0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func requirePublicationDigestField(t *testing.T, request *PublicationRequest, kind sip.HeaderType, username, uri string) {
	t.Helper()
	_, row, found := request.Message().FindHeaderByType(kind, 0)
	digest, ok := row.Digest()
	actualUsername, _ := digest.Parameter("username")
	actualURI, _ := digest.Parameter("uri")
	if !found || !ok || actualUsername != username || actualURI != uri {
		t.Fatalf("prepared credentials username=%q uri=%q, want %q and %q", actualUsername, actualURI, username, uri)
	}
}
