package auth_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

func TestStandaloneDigestRequest(t *testing.T) {
	const (
		realm  = "registrar.example.test"
		target = "sip:" + realm
		user   = "alice"
		nonce  = "standalone-challenge"
		opaque = "standalone-opaque"
	)
	const transactionHeaders = "From: <sip:alice@example.test>;tag=caller\r\n" +
		"Call-ID: standalone-digest@example.test\r\n" +
		"CSeq: 17 REGISTER\r\n" +
		"Content-Length: 0\r\n\r\n"
	const originalBranch = "z9hG4bK-standalone-original"
	request := standaloneParse(t, "REGISTER "+target+" SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP client.example.test:5060;branch="+originalBranch+"\r\n"+
		"To: <sip:alice@example.test>\r\n"+transactionHeaders)
	response := standaloneParse(t, "SIP/2.0 401 Unauthorized\r\n"+
		"Via: SIP/2.0/UDP client.example.test:5060;branch="+originalBranch+"\r\n"+
		"To: <sip:alice@example.test>;tag=registrar\r\n"+transactionHeaders)

	credential := auth.DigestCredential{Realm: realm, Username: user, Password: []byte("fixture password")}
	client, err := auth.NewDigestClient(auth.DigestClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetCredentials([]auth.DigestCredential{credential}); err != nil {
		t.Fatal(err)
	}
	var incoming *sip.Message
	var lookups int
	server, err := auth.NewDigestServer(auth.DigestServerOptions{
		Realm: realm,
		Lookup: func(query auth.DigestLookup) (auth.DigestCredential, error) {
			lookups++
			if query.Receive != incoming || query.Authorization.Type() != sip.HeaderAuthorization ||
				query.Username != user || query.Realm != realm || query.Algorithm != auth.DigestSHA256 {
				t.Fatal("lookup did not receive the selected origin credential and borrowed request")
			}
			return credential, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.AttachChallenge(response, auth.DigestChallengeOptions{Nonce: nonce, Opaque: opaque}); err != nil {
		t.Fatal(err)
	}
	response = standaloneParse(t, string(standaloneWire(t, response)))
	requireStandaloneDigest(t, response, sip.HeaderWWWAuthenticate, map[string]string{
		"realm": realm, "algorithm": "SHA-256", "nonce": nonce, "opaque": opaque, "qop": "auth",
	})

	prepared := auth.NewRequest(request)
	if err := client.Prepare(prepared, response); err != nil {
		t.Fatal(err)
	}
	_, header, _ := request.FindHeaderByType(sip.HeaderVia, 0)
	via, ok := header.Via()
	if !ok {
		t.Fatal("renewal lost the typed Via")
	}
	if _, present := via.Branch(); present {
		t.Fatal("renewal retained the previous transaction branch")
	}
	seqIndex, seq, _ := request.FindHeaderByType(sip.HeaderCSeq, 0)
	number, method, ok := seq.CSeq()
	if !ok || method.Kind() != sip.MethodRegister || number != 17 {
		t.Fatal("authentication changed the original request CSeq")
	}
	nextSequence, _, err := sip.ParseHeaderValue([]byte("CSeq"), []byte("18 REGISTER"))
	if err != nil {
		t.Fatal(err)
	}
	if err := request.ReplaceHeader(seqIndex, nextSequence); err != nil {
		t.Fatal(err)
	}
	if err := request.SetTopViaBranch([]byte("z9hG4bK-standalone-renewal")); err != nil {
		t.Fatal(err)
	}
	renewedWire := standaloneWire(t, request)
	incoming = standaloneParse(t, string(renewedWire))
	proof := requireStandaloneDigest(t, incoming, sip.HeaderAuthorization, map[string]string{
		"username": user, "realm": realm, "algorithm": "SHA-256", "uri": target,
		"nonce": nonce, "opaque": opaque, "qop": "auth", "nc": "00000001",
	})
	cnonce, _ := proof.Parameter("cnonce")
	if cnonce == "" {
		t.Fatal("modern Digest proof omitted the client nonce")
	}
	verified, err := server.Verify(incoming)
	if err != nil || verified != (auth.DigestVerification{
		SuggestedStatus: 200, Algorithm: auth.DigestSHA256, Username: user, Realm: realm,
		URI: target, Nonce: nonce, CNonce: cnonce, NonceCount: 1,
	}) || lookups != 1 {
		t.Fatalf("standalone verification failed with status %d, lookups %d, error %v", verified.SuggestedStatus, lookups, err)
	}

	if err := client.Prepare(prepared, response); !errors.Is(err, auth.ErrDigestRejectedCredentials) {
		t.Fatalf("repeated challenge error = %v, want ErrDigestRejectedCredentials", err)
	}
	if !bytes.Equal(standaloneWire(t, request), renewedWire) {
		t.Fatal("rejected challenge changed the prepared request")
	}
}

func TestStandaloneAKARejectsReadOnlyBeforeProvider(t *testing.T) {
	const headers = "From: <sip:alice@example.test>;tag=caller\r\n" +
		"To: <sip:alice@example.test>\r\n" +
		"Call-ID: standalone-aka@example.test\r\n" +
		"CSeq: 17 REGISTER\r\nContent-Length: 0\r\n\r\n"
	const networkNonce = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	const proof = "0123456789abcdef0123456789abcdef"
	message := standaloneParse(t, "REGISTER sip:registrar.example.test SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP client.example.test:5060;branch=z9hG4bK-aka\r\n"+headers)
	challenge := standaloneParse(t, "SIP/2.0 401 Unauthorized\r\n"+
		`WWW-Authenticate: Digest realm="registrar.example.test", nonce="`+networkNonce+`", algorithm=AKAv1-MD5`+"\r\n"+
		headers)
	providerCalls := 0
	client, err := auth.NewAKAClient(auth.AKACredential{
		Username: "alice", Realm: "registrar.example.test",
		Respond: func(auth.AKAPrepareInput) (string, error) {
			providerCalls++
			return proof, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	wire := standaloneWire(t, message)
	readOnly := auth.NewRequest(message.ReadOnlyView())
	if err := client.Prepare(readOnly, challenge); !errors.Is(err, auth.ErrInvalidRequest) || providerCalls != 0 {
		t.Fatalf("read-only prepare = %v, provider calls = %d", err, providerCalls)
	}
	if !bytes.Equal(standaloneWire(t, message), wire) {
		t.Fatal("read-only prepare changed the original request")
	}
	if client.Supports(auth.DigestAKAv1MD5) {
		editable, err := message.Clone()
		if err != nil {
			t.Fatal(err)
		}
		if err := client.Prepare(auth.NewRequest(editable), challenge); err != nil || providerCalls != 1 {
			t.Fatalf("editable prepare = %v, provider calls = %d", err, providerCalls)
		}
		requireStandaloneDigest(t, editable, sip.HeaderAuthorization, map[string]string{"response": proof})
	}
}

func standaloneParse(t *testing.T, wire string) *sip.Message {
	t.Helper()
	message, err := sip.Parse([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func standaloneWire(t *testing.T, message *sip.Message) []byte {
	t.Helper()
	size, err := message.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, size)
	n, err := message.WriteToBuffer(buf)
	if err != nil {
		t.Fatal(err)
	}
	return buf[:n]
}

func requireStandaloneDigest(t *testing.T, message *sip.Message, kind sip.HeaderType, want map[string]string) sip.DigestField {
	t.Helper()
	index, header, _ := message.FindHeaderByType(kind, 0)
	field, ok := header.Digest()
	if !ok {
		t.Fatalf("missing typed Digest header of kind %v", kind)
	}
	if _, _, duplicate := message.FindHeaderByType(kind, index+1); duplicate {
		t.Fatalf("unexpected second Digest header of kind %v", kind)
	}
	for name, value := range want {
		if got, ok := field.Parameter(name); !ok || got != value {
			t.Errorf("Digest parameter %q = %q, present %t, want %q", name, got, ok, value)
		}
	}
	return field
}
