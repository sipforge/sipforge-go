package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	continuationRealm  = "deferred.example.test"
	continuationNonce  = "deferred-fixture-nonce"
	continuationUser   = "deferred-user"
	continuationSecret = "public-deferred-fixture"
	continuationCallID = "deferred-register@example.test"
	continuationCSeq   = 72
)

func continuationCredential() DigestCredential {
	return DigestCredential{Realm: continuationRealm, Username: continuationUser, Password: []byte(continuationSecret)}
}

func continuationOffer() string {
	return fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=SHA-256, qop="auth"`, continuationRealm, continuationNonce)
}

func continuationRequest(t *testing.T, e *Endpoint, target string) *SendContext {
	t.Helper()
	return preparationSend(t, e, RequestSpec{
		Method:     preparationMethod(t, []byte("REGISTER")),
		TargetText: []byte(target),
		FromText:   []byte("<sip:subscriber@example.test>;tag=deferred"),
		ToText:     []byte("<sip:subscriber@example.test>"),
		CallIDText: []byte(continuationCallID),
		CSeq:       continuationCSeq,
		HasCSeq:    true,
	})
}

func TestDigestContinuationDeclineFallsBackToOriginPreparation(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const target = "sip:registrar.example.test"
	out := continuationRequest(t, e, target)
	t.Cleanup(out.Release)
	client := testDigestClient(t, auth.DigestClientOptions{}, continuationCredential())
	challenge := testDigestChallenge(t, 401, continuationOffer())
	var declined *DigestContinuation
	calls := 0
	prepared, err := out.HandleDigestChallenge(t.Context(), client, challenge, DigestContinuationOptions{
		Handler: func(session *auth.DigestClient, token *DigestContinuation, request *SendContext, response MessageView) bool {
			calls++
			if session != client || token == nil || request != out || response != challenge {
				t.Error("challenge handler did not borrow the original session, token, request and response")
			}
			declined = token
			return false
		},
		Submit: func(*SendContext) error {
			t.Error("synchronous preparation called the submission callback")
			return errors.New("unexpected submission")
		},
	})
	if err != nil || prepared == nil || prepared == out || prepared.Message() != out.Message() || calls != 1 {
		t.Fatalf("decline returned %v, %v with %d callbacks; want one additional reference", prepared, err, calls)
	}
	t.Cleanup(prepared.Release)
	if preparedCSeq(t, prepared.Message()) != continuationCSeq {
		t.Fatal("synchronous preparation changed the CSeq")
	}
	field := testDigestField(t, prepared.Message(), sip.HeaderAuthorization)
	requireReferenceDigestProof(t, field, DigestSHA256, continuationUser, continuationRealm, continuationSecret, "REGISTER", target, continuationNonce, false)
	if got := testDigestFields(t, prepared.Message(), sip.HeaderProxyAuthorization); len(got) != 0 {
		t.Fatalf("origin preparation added %d proxy authorization fields", len(got))
	}
	if err := declined.Resume(out, challenge); !errors.Is(err, ErrDigestContinuationUnavailable) {
		t.Fatalf("resume declined continuation = %v", err)
	}
	if err := declined.Abandon(); !errors.Is(err, ErrDigestContinuationUnavailable) {
		t.Fatalf("abandon declined continuation = %v", err)
	}
}

func continuationResponseWire(t *testing.T, request *sip.Message, status int, extraFields string) []byte {
	t.Helper()
	return []byte(fmt.Sprintf("SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s;tag=deferred-peer\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
		status, sip.DefaultReasonPhrase(status),
		preparedHeader(t, request, sip.HeaderVia).Value(),
		preparedHeader(t, request, sip.HeaderFrom).Value(),
		preparedHeader(t, request, sip.HeaderTo).Value(),
		preparedHeader(t, request, sip.HeaderCallID).Value(),
		preparedHeader(t, request, sip.HeaderCSeq).Value(),
		extraFields))
}

func TestDigestContinuationResumesREGISTERThroughStatefulUDPSender(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: TransactionTimers{
		T1: 5 * time.Second, T2: 5 * time.Second, T4: 2 * time.Second, TD: 5 * time.Second,
	}})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const barrierID = "after-deferred-register@example.test"
	ingress := make(chan string, 1)
	registerEndpointDispatchTest(t, e, Module{
		Name: "digest-continuation-ingress",
		ReceiveRequest: func(in *ReceiveContext) bool {
			ingress <- transactionIndexCallID(in)
			return true
		},
	})
	target := "sip:" + udpEndpointTestAddr(peer).String()
	initial := continuationRequest(t, e, target)
	t.Cleanup(initial.Release)
	sibling := initial.Retain()
	if sibling == nil {
		t.Fatal("could not retain original request before initial submission")
	}
	t.Cleanup(sibling.Release)

	client := testDigestClient(t, auth.DigestClientOptions{})
	ctx := t.Context()
	type deferredChallenge struct {
		token     *DigestContinuation
		request   *SendContext
		challenge *sip.Message
		err       error
	}
	deferred := make(chan deferredChallenge, 1)
	final := make(chan TransactionEvent, 1)
	sendOptions := StatefulRequestOptions{StatelessOptions: StatelessOptions{Transport: transport}}
	_, err := e.SendStatefulRequest(ctx, initial, sendOptions, func(_ *Transaction, event TransactionEvent) {
		if event.StatusCode != 407 || event.Receive == nil {
			deferred <- deferredChallenge{err: errors.Join(fmt.Errorf("initial transaction ended with status %d", event.StatusCode), event.Err)}
			return
		}
		challenge := event.Receive.Message()
		var accepted deferredChallenge
		result, err := sibling.HandleDigestChallenge(ctx, client, challenge, DigestContinuationOptions{
			Handler: func(session *auth.DigestClient, token *DigestContinuation, challenged *SendContext, response MessageView) bool {
				if session != client || token == nil || challenged != sibling || response != challenge {
					accepted.err = errors.New("handler did not receive the live challenge and original prepared request")
					return false
				}
				accepted.token, accepted.request = token, challenged.Retain()
				if accepted.request == nil {
					accepted.err = errors.New("handler could not retain the challenged request")
					return false
				}
				t.Cleanup(accepted.request.Release)
				accepted.challenge, accepted.err = response.Clone()
				return accepted.err == nil
			},
			Submit: func(request *SendContext) error {
				_, err := e.SendStatefulRequest(ctx, request, sendOptions, func(_ *Transaction, event TransactionEvent) {
					event.Receive = nil
					final <- event
				})
				return err
			},
		})
		if result != nil {
			result.Release()
			accepted.err = errors.New("accepting the challenge returned a prepared request")
		}
		accepted.err = errors.Join(accepted.err, err)
		deferred <- accepted
	})
	if err != nil || initial.Message() != nil {
		t.Fatalf("admit initial REGISTER = %v, transferred = %t", err, initial.Message() == nil)
	}
	wire, source := readEndpointUDPTest(t, peer)
	if source != transport.LocalAddr() {
		t.Fatalf("initial REGISTER source = %v; want %v", source, transport.LocalAddr())
	}
	first, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	if string(first.Method().Token()) != "REGISTER" || preparedCSeq(t, first) != continuationCSeq {
		t.Fatal("initial wire does not contain REGISTER at the expected CSeq")
	}
	if got := testDigestFields(t, first, sip.HeaderProxyAuthorization); len(got) != 0 {
		t.Fatalf("initial REGISTER already has %d proxy authorization fields", len(got))
	}
	published := transport.PublishedAddr()
	firstBranch := statelessWireVia(t, wire, "UDP", published.Host, published.Port, sip.ViaRPortBare)
	writeEndpointUDPTest(t, peer, source, continuationResponseWire(t, first, 407, "Proxy-Authenticate: "+continuationOffer()+"\r\n"))
	got := endpointAwait(t, deferred)
	if got.err != nil || got.token == nil || got.request == nil || got.challenge == nil || got.challenge.StatusCode() != 407 {
		t.Fatalf("defer 407 = token %v, request %v, challenge %v, error %v", got.token, got.request, got.challenge, got.err)
	}
	writeEndpointUDPTest(t, peer, source, transactionIndexRequest(
		"OPTIONS", "z9hG4bK-after-deferred-register", udpEndpointTestAddr(peer).String(), "deferred", "", barrierID, 1))
	if id := endpointAwait(t, ingress); id != barrierID {
		t.Fatalf("ingress barrier observed Call-ID %q; want %q", id, barrierID)
	}
	requireEndpointUDPQuiet(t, peer)
	if err := client.SetCredentials([]DigestCredential{continuationCredential()}); err != nil {
		t.Fatal(err)
	}
	if err := got.token.Resume(got.request, got.challenge); err != nil {
		t.Fatalf("resume REGISTER = %v", err)
	}
	renewedWire, renewedSource := readEndpointUDPTest(t, peer)
	if renewedSource != source {
		t.Fatalf("renewed REGISTER source = %v; want %v", renewedSource, source)
	}
	renewed, err := sip.Parse(renewedWire)
	if err != nil {
		t.Fatal(err)
	}
	renewedBranch := statelessWireVia(t, renewedWire, "UDP", published.Host, published.Port, sip.ViaRPortBare)
	firstID, _ := preparedHeader(t, first, sip.HeaderCallID).CallID()
	nextID, _ := preparedHeader(t, renewed, sip.HeaderCallID).CallID()
	if string(firstID) != continuationCallID || !bytes.Equal(firstID, nextID) ||
		string(renewed.Method().Token()) != "REGISTER" || preparedCSeq(t, renewed) != continuationCSeq+1 || renewedBranch == firstBranch {
		t.Fatalf("resubmission changed identity incorrectly: Call-ID %q, branch %q after %q", nextID, renewedBranch, firstBranch)
	}
	field := testDigestField(t, renewed, sip.HeaderProxyAuthorization)
	requireReferenceDigestProof(t, field, DigestSHA256, continuationUser, continuationRealm, continuationSecret, "REGISTER", target, continuationNonce, false)
	testDigestEqual(t, field, map[string]string{"nc": "00000001", "qop": "auth"})
	if fields := testDigestFields(t, renewed, sip.HeaderAuthorization); len(fields) != 0 {
		t.Fatalf("proxy resubmission emitted %d origin authorization fields", len(fields))
	}
	writeEndpointUDPTest(t, peer, renewedSource, continuationResponseWire(t, renewed, 200, ""))
	if event := endpointAwait(t, final); event.Kind != TransactionReceive || event.StatusCode != 200 || event.Err != nil {
		t.Fatalf("authenticated transaction ended with kind %v, status %d, error %v", event.Kind, event.StatusCode, event.Err)
	}
	if got.request.Message() == nil {
		t.Fatal("acceptance consumed the application's retained reference")
	}
	if err := got.token.Resume(got.request, got.challenge); !errors.Is(err, ErrDigestContinuationUnavailable) {
		t.Fatalf("second resume = %v", err)
	}
	requireEndpointUDPQuiet(t, peer)
}

func acceptDigestContinuation(t *testing.T, client *auth.DigestClient, ctx context.Context, out *SendContext, challenge MessageView, submit func(*SendContext) error, abandoned func(int)) *DigestContinuation {
	t.Helper()
	var token *DigestContinuation
	prepared, err := out.HandleDigestChallenge(ctx, client, challenge, DigestContinuationOptions{
		Handler: func(_ *auth.DigestClient, continuation *DigestContinuation, _ *SendContext, _ MessageView) bool {
			token = continuation
			return true
		},
		Submit:    submit,
		Abandoned: abandoned,
	})
	if err != nil || prepared != nil || token == nil {
		t.Fatalf("accept challenge = %v, %v, token %v", prepared, err, token)
	}
	return token
}

func TestDigestContinuationRejectedSubmissionReleasesItsReference(t *testing.T) {
	var report ReferenceReport
	e := newEndpointTest(t, Config{ReferenceDiagnostics: &ReferenceDiagnosticsOptions{
		MaxEntries: 8,
		Report:     func(snapshot ReferenceReport) { report = snapshot },
	}})
	t.Cleanup(func() { _ = e.Close() })
	const target = "sip:registrar.example.test"
	out := continuationRequest(t, e, target)
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	client := testDigestClient(t, auth.DigestClientOptions{}, continuationCredential())
	challenge := testDigestChallenge(t, 407, continuationOffer())
	rejected := errors.New("owner refused submission")
	var attempted *SendContext
	calls := 0
	token := acceptDigestContinuation(t, client, t.Context(), out, challenge, func(renewed *SendContext) error {
		calls++
		attempted = renewed
		if renewed == out || renewed.Message() != out.Message() {
			t.Error("submission did not receive another reference to the original prepared request")
		}
		return rejected
	}, nil)
	if err := token.Resume(out, challenge); !errors.Is(err, rejected) {
		t.Fatalf("rejected resume = %v; want %v", err, rejected)
	}
	if calls != 1 || attempted == nil || attempted.Message() != nil || out.Message() == nil || preparedCSeq(t, out.Message()) != continuationCSeq+1 {
		t.Fatalf("after rejection got %d calls, submitted handle %v and caller handle %v", calls, attempted, out)
	}
	testDigestField(t, out.Message(), sip.HeaderProxyAuthorization)
	if err := token.Resume(out, challenge); !errors.Is(err, ErrDigestContinuationUnavailable) || calls != 1 {
		t.Fatalf("rejected token could be submitted again: %v, %d calls", err, calls)
	}
	out.Release()
	if err := e.Close(); err != nil || len(report.References) != 0 || report.Omitted != 0 {
		t.Fatalf("reference report after rejection = %+v, close error %v", report, err)
	}
}

func TestDigestContinuationCopiesShareAdmissionDuringSubmission(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	out := continuationRequest(t, e, "sip:registrar.example.test")
	t.Cleanup(out.Release)
	client := testDigestClient(t, auth.DigestClientOptions{}, continuationCredential())
	challenge := testDigestChallenge(t, 407, continuationOffer())
	called := make(chan struct{}, 2)
	release := make(chan struct{})
	token := acceptDigestContinuation(t, client, t.Context(), out, challenge, func(renewed *SendContext) error {
		called <- struct{}{}
		select {
		case <-release:
			renewed.Release()
			return nil
		case <-t.Context().Done():
			return t.Context().Err()
		}
	}, nil)
	alias := *token
	first := make(chan error, 1)
	go func() { first <- token.Resume(out, challenge) }()
	defer func() {
		close(release)
		if err := endpointAwait(t, first); err != nil {
			t.Errorf("winning submission = %v", err)
		}
	}()
	endpointAwait(t, called)
	const contenders = 8
	results := make(chan error, contenders)
	for i := range contenders {
		go func() {
			if i%2 == 0 {
				results <- alias.Resume(nil, nil)
			} else {
				results <- alias.Abandon()
			}
		}()
	}
	for range contenders {
		if err := endpointAwait(t, results); !errors.Is(err, ErrDigestContinuationUnavailable) {
			t.Errorf("second use while the winner is submitting = %v", err)
		}
	}
}

func TestDigestContinuationAbandonmentAndOwnerCancellation(t *testing.T) {
	stopped := errors.New("sending owner stopped")
	for _, tc := range []struct {
		name     string
		canceled bool
		resume   bool
	}{
		{name: "abandon"},
		{name: "abandon-after-owner-stops", canceled: true},
		{name: "resume-after-owner-stops", canceled: true, resume: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			out := continuationRequest(t, e, "sip:registrar.example.test")
			t.Cleanup(out.Release)
			via, _, present := out.Message().FindHeaderByName([]byte("Via"), nil, 0)
			if !present {
				t.Fatal("prepared request has no Via placeholder")
			}
			sentBy := preparationHeader(t, "Via", []byte("SIP/2.0/UDP client.example.test:5060;branch=z9hG4bK-abandoned"))
			if err := out.Message().ReplaceHeader(via, sentBy); err != nil {
				t.Fatal(err)
			}
			before := encodePrepared(t, out.Message())
			client := testDigestClient(t, auth.DigestClientOptions{}, continuationCredential())
			challenge := testDigestChallenge(t, 401, continuationOffer())
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			abandoned := []int{}
			token := acceptDigestContinuation(t, client, ctx, out, challenge, func(*SendContext) error {
				t.Error("abandoned or canceled continuation attempted submission")
				return errors.New("unexpected submission")
			}, func(status int) { abandoned = append(abandoned, status) })
			var err error
			if tc.canceled {
				cancel(stopped)
			}
			if tc.resume {
				err = token.Resume(out, challenge)
			} else {
				err = token.Abandon()
			}
			if tc.canceled {
				if !errors.Is(err, stopped) || len(abandoned) != 0 {
					t.Fatalf("canceled use = %v with abandonment callbacks %v", err, abandoned)
				}
			} else if err != nil || len(abandoned) != 1 || abandoned[0] != 401 {
				t.Fatalf("abandon = %v with status callbacks %v; want one 401", err, abandoned)
			}
			if err := token.Resume(out, challenge); !errors.Is(err, ErrDigestContinuationUnavailable) {
				t.Fatalf("use after abandonment or cancellation = %v", err)
			}
			if !bytes.Equal(before, encodePrepared(t, out.Message())) {
				t.Fatal("abandonment or cancellation changed the request")
			}
		})
	}
}

func TestDigestContinuationFailedPreflightConsumesTokenWithoutPreparing(t *testing.T) {
	for _, name := range []string{"wrong-request", "changed-response", "exhausted-cseq", "duplicate-cseq", "wrong-method"} {
		t.Run(name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			const target = "sip:registrar.example.test"
			out := continuationRequest(t, e, target)
			t.Cleanup(out.Release)
			client := testDigestClient(t, auth.DigestClientOptions{}, continuationCredential())
			challenge := testDigestChallenge(t, 407, continuationOffer())
			request, response := out, challenge
			want := ErrInvalidTransaction
			switch name {
			case "wrong-request":
				request = continuationRequest(t, e, target)
				t.Cleanup(request.Release)
			case "changed-response":
				response = testDigestChallenge(t, 407, digestOffer(continuationRealm, "different-nonce", "SHA-256"))
				want = ErrInvalidDigestChallenge
			case "duplicate-cseq":
				if err := out.Message().AppendHeader(preparedHeader(t, out.Message(), sip.HeaderCSeq)); err != nil {
					t.Fatal(err)
				}
			case "exhausted-cseq", "wrong-method":
				value := fmt.Sprintf("%d REGISTER", math.MaxInt32)
				if name == "wrong-method" {
					value = fmt.Sprintf("%d OPTIONS", continuationCSeq)
				}
				index, _, _ := out.Message().FindHeaderByType(sip.HeaderCSeq, 0)
				if err := out.Message().ReplaceHeader(index, preparationHeader(t, "CSeq", []byte(value))); err != nil {
					t.Fatal(err)
				}
			}
			token := acceptDigestContinuation(t, client, t.Context(), out, challenge, func(*SendContext) error {
				t.Error("failed preflight submitted a request")
				return errors.New("unexpected submission")
			}, nil)
			if err := token.Resume(request, response); !errors.Is(err, want) {
				t.Fatalf("resume after %s = %v; want %v", name, err, want)
			}
			if err := token.Resume(out, challenge); !errors.Is(err, ErrDigestContinuationUnavailable) {
				t.Fatalf("resume after failed preflight = %v", err)
			}
			for _, attempt := range []*SendContext{out, request} {
				if got := testDigestFields(t, attempt.Message(), sip.HeaderProxyAuthorization); len(got) != 0 {
					t.Fatalf("failed preflight prepared %d proxy authorization fields", len(got))
				}
			}
		})
	}
}

func TestDigestContinuationRejectsChangedTransactionOnSameRequest(t *testing.T) {
	for _, tc := range []struct {
		name        string
		header      string
		replacement string
	}{
		{name: "call-id", header: "Call-ID", replacement: "changed-transaction@example.test"},
		{name: "sequence", header: "CSeq", replacement: "99 REGISTER"},
		{name: "request-uri", replacement: "sip:changed-route.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			out := continuationRequest(t, e, "sip:registrar.example.test")
			t.Cleanup(out.Release)
			client := testDigestClient(t, auth.DigestClientOptions{}, continuationCredential())
			challenge := testDigestChallenge(t, 407, continuationOffer())
			calls := 0
			token := acceptDigestContinuation(t, client, t.Context(), out, challenge, func(*SendContext) error {
				calls++
				return errors.New("unexpected submission")
			}, nil)
			sibling := out.Retain()
			if sibling == nil || sibling.Message() != out.Message() {
				t.Fatal("could not retain an alias to the same prepared request")
			}
			t.Cleanup(sibling.Release)
			var checkAndRestore func()
			if tc.header == "" {
				route := preparationHeader(t, "Route", []byte("<"+tc.replacement+">"))
				if err := sibling.Message().AppendHeader(route); err != nil {
					t.Fatal(err)
				}
				if _, err := sibling.PrepareRequestRoute(RequestRouteOptions{}); err != nil {
					t.Fatal(err)
				}
				checkAndRestore = func() {
					current, err := out.Message().RequestTargetText()
					if err != nil || string(current) != tc.replacement {
						t.Errorf("refusal changed target to %q, %v; want %q", current, err, tc.replacement)
					}
					if restored, err := sibling.RestoreRequestRoute(); err != nil || !restored {
						t.Fatalf("restore original target = %t, %v", restored, err)
					}
				}
			} else {
				index, original, found := sibling.Message().FindHeaderByName([]byte(tc.header), nil, 0)
				if !found {
					t.Fatalf("request missing %s", tc.header)
				}
				original = original.Clone()
				if err := sibling.Message().ReplaceHeader(index, preparationHeader(t, tc.header, []byte(tc.replacement))); err != nil {
					t.Fatal(err)
				}
				checkAndRestore = func() {
					_, current, found := out.Message().FindHeaderByName([]byte(tc.header), nil, 0)
					if !found || string(current.Value()) != tc.replacement {
						t.Errorf("refusal changed %s to %q; want %q", tc.header, current.Value(), tc.replacement)
					}
					if err := sibling.Message().ReplaceHeader(index, original); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := token.Resume(sibling, challenge); !errors.Is(err, ErrInvalidTransaction) {
				t.Errorf("resume after %s change = %v; want invalid transaction", tc.name, err)
			}
			if calls != 0 || len(testDigestFields(t, out.Message(), sip.HeaderProxyAuthorization)) != 0 {
				t.Error("changed transaction was prepared or submitted")
			}
			checkAndRestore()
			if err := token.Resume(out, challenge); !errors.Is(err, ErrDigestContinuationUnavailable) {
				t.Fatalf("token after restoring original identity = %v; want unavailable", err)
			}
		})
	}
}

func TestDigestContinuationArmsAliasWhenHandlerClearsWrapper(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	out := continuationRequest(t, e, "sip:registrar.example.test")
	t.Cleanup(out.Release)
	client := testDigestClient(t, auth.DigestClientOptions{}, continuationCredential())
	challenge := testDigestChallenge(t, 407, continuationOffer())
	var saved DigestContinuation
	var abandonedStatus int
	prepared, err := out.HandleDigestChallenge(t.Context(), client, challenge, DigestContinuationOptions{
		Handler: func(_ *auth.DigestClient, token *DigestContinuation, _ *SendContext, _ MessageView) bool {
			saved = *token
			*token = DigestContinuation{}
			return true
		},
		Submit: func(*SendContext) error {
			t.Error("abandoned alias attempted submission")
			return errors.New("unexpected submission")
		},
		Abandoned: func(status int) { abandonedStatus = status },
	})
	if err != nil || prepared != nil {
		t.Fatalf("accepted handler that saved token value = %v, %v", prepared, err)
	}
	if err := saved.Abandon(); err != nil || abandonedStatus != 407 {
		t.Fatalf("abandon saved alias = %v, status %d; want 407", err, abandonedStatus)
	}
	if err := saved.Resume(out, challenge); !errors.Is(err, ErrDigestContinuationUnavailable) {
		t.Fatalf("abandoned alias could be reused: %v", err)
	}
}

func TestDigestContinuationRefusesACKAndCANCELBeforeHandler(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	client := testDigestClient(t, auth.DigestClientOptions{}, continuationCredential())
	for _, method := range []string{"ACK", "CANCEL"} {
		t.Run(method, func(t *testing.T) {
			out := preparationSend(t, e, RequestSpec{
				Method:     preparationMethod(t, []byte(method)),
				TargetText: []byte("sip:registrar.example.test"),
				FromText:   []byte("<sip:subscriber@example.test>;tag=deferred"),
				ToText:     []byte("<sip:registrar.example.test>"),
				CallIDText: []byte(continuationCallID),
			})
			t.Cleanup(out.Release)
			challenge := testDigestChallenge(t, 401, continuationOffer())
			prepared, err := out.HandleDigestChallenge(t.Context(), client, challenge, DigestContinuationOptions{
				Handler: func(*auth.DigestClient, *DigestContinuation, *SendContext, MessageView) bool {
					t.Error("handler ran for a method that cannot be challenged")
					return false
				},
			})
			if prepared != nil || !errors.Is(err, ErrInvalidDigestChallenge) {
				t.Fatalf("HandleChallenge for %s = %v, %v", method, prepared, err)
			}
			if len(testDigestFields(t, out.Message(), sip.HeaderAuthorization)) != 0 {
				t.Fatalf("HandleChallenge prepared a proof for %s", method)
			}
		})
	}
}

func TestDigestContinuationFindsCSeqAfterReplacingEarlierStaleProof(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const target = "sip:registrar.example.test"
	out := continuationRequest(t, e, target)
	t.Cleanup(out.Release)
	client := testDigestClient(t, auth.DigestClientOptions{}, continuationCredential())
	oldChallenge := testDigestChallenge(t, 407, digestOffer(continuationRealm, "old-fixture-nonce", "SHA-256"))
	testDigestRenew(t, client, out, oldChallenge)
	message := out.Message()
	cseqIndex, cseq, _ := message.FindHeaderByType(sip.HeaderCSeq, 0)
	proof, ok, err := message.RemoveHeaderByType(sip.HeaderProxyAuthorization, 0)
	if err != nil || !ok {
		t.Fatalf("move previous proxy proof = %t, %v", ok, err)
	}
	if err := message.ReplaceHeader(cseqIndex, proof); err != nil {
		t.Fatal(err)
	}
	if err := message.AppendHeader(cseq); err != nil {
		t.Fatal(err)
	}
	marker := preparationHeader(t, "X-After-CSeq", []byte("preserve-row"))
	if err := message.AppendHeader(marker); err != nil {
		t.Fatal(err)
	}
	stale := testDigestChallenge(t, 407, continuationOffer()+", stale=true")
	token := acceptDigestContinuation(t, client, t.Context(), out, stale, func(renewed *SendContext) error {
		defer renewed.Release()
		request := renewed.Message()
		if got := preparedCSeq(t, request); got != continuationCSeq+1 {
			t.Errorf("CSeq after replacing earlier stale proof = %d; want %d", got, continuationCSeq+1)
		}
		index, _, _ := request.FindHeaderByType(sip.HeaderCSeq, 0)
		markerIndex, header, found := request.FindHeaderByName([]byte("X-After-CSeq"), nil, 0)
		if !found || markerIndex != index+1 || string(header.Value()) != "preserve-row" {
			t.Error("resumption changed the header following CSeq")
		}
		field := testDigestField(t, request, sip.HeaderProxyAuthorization)
		testDigestEqual(t, field, map[string]string{"nonce": continuationNonce, "nc": "00000001"})
		return nil
	}, nil)
	if err := token.Resume(out, stale); err != nil {
		t.Fatalf("resuming with stale credentials = %v", err)
	}
}
