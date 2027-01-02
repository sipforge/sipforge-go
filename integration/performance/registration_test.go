package performance_test

import (
	"bytes"
	"context"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/registration"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	loadRealm = "performance.invalid"
	loadNonce = "local-synthetic-nonce"
	loadUser  = "benchmark"
)

func loadCredential() auth.DigestCredential {
	return auth.DigestCredential{
		Realm: loadRealm, Username: loadUser,
		Password:  []byte("synthetic-local-password"),
		Algorithm: auth.DigestSHA256,
	}
}

// loadBinding is a bounded fixture record. The local synthetic registrar
// authorizes the initial binding and recognizes renewals on its original peer.
type loadBinding struct {
	peer    netip.AddrPort
	contact *sip.URI
	cseq    uint32
	expires time.Time
}

func verifyLoadDigest(message sipforge.MessageView) bool {
	server, err := auth.NewDigestServer(auth.DigestServerOptions{
		Realm: loadRealm,
		Lookup: func(query auth.DigestLookup) (auth.DigestCredential, error) {
			if query.Username != loadUser {
				return auth.DigestCredential{}, fmt.Errorf("unknown benchmark account")
			}
			return loadCredential(), nil
		},
	})
	if err != nil {
		return false
	}
	proof, err := server.Verify(message)
	return err == nil && proof.Nonce == loadNonce && proof.SuggestedStatus == 200
}

func (w *workloadEndpoint) registrationResponse(in *sipforge.ReceiveContext, p runPlan) (int, []sip.Header) {
	message := in.Message()
	id := workloadHeader(message, "Call-ID")
	peer, hasPeer := in.Peer()
	var contact, expires sip.Header
	var cseq uint32
	for i := range message.HeaderCount() {
		h, _ := message.HeaderAt(i)
		switch h.Type() {
		case sip.HeaderContact:
			contact = h
		case sip.HeaderExpires:
			expires = h
		case sip.HeaderCSeq:
			cseq, _, _ = h.CSeq()
		}
	}
	address, contactOK := contact.Address()
	interval, expiresOK := expires.NumericValue()
	if id == "" || !hasPeer || !contactOK || !expiresOK || cseq == 0 || interval > 2 {
		return 400, nil
	}
	removing := interval == 0
	now := time.Now()

	state := w.shared
	state.registrationMu.Lock()
	defer state.registrationMu.Unlock()
	current, exists := state.bindings[id]
	exists = exists && now.Before(current.expires)
	if exists && (current.peer != peer || !current.contact.Match(address.URI(), sip.SIPURIMatchOptions{}) || cseq < current.cseq) {
		return 403, nil
	}
	if !exists {
		if removing {
			return 200, []sip.Header{expires}
		}
		if p.Scenario == "register-auth" && !verifyLoadDigest(message) {
			challenge, _, err := sip.ParseHeaderValue([]byte("WWW-Authenticate"),
				[]byte(`Digest realm="performance.invalid", nonce="local-synthetic-nonce", algorithm=SHA-256, qop="auth"`))
			if err != nil {
				w.counters.error(err)
				return 500, nil
			}
			w.counters.challengeReplies.Add(1)
			return 401, []sip.Header{challenge}
		}
		// Keep the fixture bounded even when arrivals fail to deregister.
		if len(state.bindings) >= max(64, p.InFlight*4) {
			for key, entry := range state.bindings {
				if !now.Before(entry.expires) {
					delete(state.bindings, key)
				}
			}
			if len(state.bindings) >= max(64, p.InFlight*4) {
				w.counters.capacityFailures.Add(1)
				return 503, nil
			}
		}
		if state.bindings == nil {
			state.bindings = make(map[string]loadBinding)
		}
		current = loadBinding{peer: peer, contact: address.URI().Clone(), cseq: cseq}
		w.counters.registrations.Add(1)
	} else if cseq > current.cseq {
		if removing {
			w.counters.deregistrations.Add(1)
		} else {
			w.counters.refreshes.Add(1)
		}
	}
	if removing {
		delete(state.bindings, id)
		return 200, []sip.Header{expires}
	}
	current.cseq = cseq
	current.expires = now.Add(time.Duration(interval) * time.Second)
	state.bindings[id] = current
	return 200, []sip.Header{contact, expires}
}

func (w *workloadEndpoint) respondRegistration(ctx context.Context, in *sipforge.ReceiveContext, p runPlan) bool {
	if !bytes.Equal(in.Message().Method().Token(), []byte("REGISTER")) {
		return false
	}
	code, extra := w.registrationResponse(in, p)
	_, _, err := w.ep.Respond(ctx, in, code, "", extra, nil, sipforge.ResponseSendOptions{}, func(_ *sipforge.SendContext, result sipforge.StatelessResult) bool {
		w.counters.error(result.Err)
		return false
	})
	w.counters.error(err)
	return true
}

type registrationCompletionTracker struct {
	mu            sync.Mutex
	sequence      uint32
	seen, removed bool
}

func (tracker *registrationCompletionTracker) accept(sequence uint32, unregister bool) bool {
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if tracker.seen && (sequence <= tracker.sequence || tracker.removed) {
		return false
	}
	tracker.seen, tracker.sequence, tracker.removed = true, sequence, unregister
	return true
}

func (w *workloadEndpoint) runRegistration(ctx context.Context, id int, p runPlan) outcome {
	scheme := "sip"
	if strings.HasPrefix(w.uri, "sips:") {
		scheme = "sips"
	}
	registrar := strings.Replace(w.uri, "load@", "", 1)
	contact, _, err := sip.ParseHeaderValue([]byte("Contact"),
		fmt.Appendf(nil, "<%s:device-%d@127.0.0.1>", scheme, id))
	if err != nil {
		return outcomeFailed
	}
	options := registration.Options{
		RegistrarText: []byte(registrar),
		FromText:      fmt.Appendf(nil, "<%s:account-%d@performance.invalid>", scheme, id),
		ToText:        fmt.Appendf(nil, "<%s:account-%d@performance.invalid>", scheme, id),
		Contacts:      []sip.Header{contact},
		Expires:       registration.Expiry{Present: true, Seconds: 2},
	}
	if p.Scenario == "register-auth" {
		digest, err := auth.NewDigestClient(auth.DigestClientOptions{})
		if err != nil {
			return outcomeFailed
		}
		if err := digest.SetCredentials([]auth.DigestCredential{loadCredential()}); err != nil {
			return outcomeFailed
		}
		options.Digest = digest
	}
	client, err := registration.NewClient(w.ep, options)
	if err != nil {
		w.counters.error(err)
		return outcomeFailed
	}
	defer func() { _ = client.Destroy(true) }()

	type completion struct {
		code       int
		err        error
		unregister bool
		cseq       uint32
	}
	results := make(chan completion, 4)
	var tracker registrationCompletionTracker
	send := registration.SendOptions{
		StatelessOptions: sipforge.StatelessOptions{Transport: w.transport, TLSClientPolicy: w.policy},
		AutoRefresh:      true, RefreshLead: time.Second,
		OnTransaction: func(_ *registration.Client, result registration.Result) {
			if result.Code == 401 {
				w.counters.challenges.Add(1)
			}
		},
		OnComplete: func(_ *registration.Client, result registration.Result) {
			if !tracker.accept(result.CSeq, result.Unregister) {
				w.counters.duplicateCompletions.Add(1)
				return
			}
			select {
			case results <- completion{result.Code, result.Err, result.Unregister, result.CSeq}:
			case <-ctx.Done():
			default:
				w.counters.duplicateCompletions.Add(1)
			}
		},
	}
	submit := func(mode registration.Mode, opts registration.SendOptions) outcome {
		out, err := client.PrepareRegister(mode)
		if err != nil {
			w.counters.error(err)
			return workloadFailure(err, true)
		}
		if _, err := client.Send(ctx, out, opts); err != nil {
			out.Release()
			w.counters.error(err)
			return workloadFailure(err, true)
		}
		return outcomeSuccess
	}
	var previous uint32
	await := func(unregister bool) outcome {
		select {
		case result := <-results:
			if result.err != nil {
				w.counters.error(result.err)
				return workloadFailure(result.err, false)
			}
			if result.code == 408 {
				return outcomeTimedOut
			}
			if result.code != 200 || result.unregister != unregister {
				return outcomeFailed
			}
			if previous != 0 && result.cseq <= previous {
				return outcomeAccountingError
			}
			previous = result.cseq
			return outcomeSuccess
		case <-ctx.Done():
			return workloadFailure(ctx.Err(), false)
		}
	}
	if status := submit(registration.Update, send); status != outcomeSuccess {
		return status
	}
	if status := await(false); status != outcomeSuccess {
		return status
	}
	w.counters.registrations.Add(1)
	w.counters.liveRegistrations.Add(1)
	defer w.counters.liveRegistrations.Add(-1)
	if status := await(false); status != outcomeSuccess {
		return status
	}
	w.counters.refreshes.Add(1)
	send.AutoRefresh = false
	if status := submit(registration.Unregister, send); status != outcomeSuccess {
		return status
	}
	if status := await(true); status != outcomeSuccess {
		return status
	}
	w.counters.deregistrations.Add(1)
	return outcomeSuccess
}

func TestRegistrationWorkload(t *testing.T) {
	for _, scenario := range []string{"register", "register-auth"} {
		for _, transport := range []string{"udp", "wss"} {
			t.Run(scenario+"/"+transport, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				plan := defaultPlan()
				plan.Scenario, plan.Transport = scenario, transport
				server, err := newWorkloadServer(ctx, plan)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := server.Close(); err != nil {
						t.Error(err)
					}
				}()
				client, err := newWorkloadClient(ctx, plan, server.Ready())
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := client.Close(); err != nil {
						t.Error(err)
					}
				}()
				if result := client.Run(ctx, 1); result != outcomeSuccess {
					t.Fatalf("registration flow %s, client %v, server %v", result, client.Snapshot(), server.Snapshot())
				}
				stats := client.Snapshot()
				if stats["registrations"] != 1 || stats["refreshes"] != 1 || stats["deregistrations"] != 1 {
					t.Fatalf("registration counts: %v", stats)
				}
				if scenario == "register-auth" && (stats["challenges"] != 1 || server.Snapshot()["challenge_replies"] != 1) {
					t.Fatalf("missing authentication retry: %v", stats)
				}
				if serverStats := server.Snapshot(); serverStats["registrations"] != 1 || serverStats["refreshes"] != 1 || serverStats["deregistrations"] != 1 {
					t.Fatalf("fixture counts: %v", serverStats)
				}
				if transport == "wss" && server.Snapshot()["observed_stream_establishments"] != 1 {
					t.Fatal("registration flow was not reused")
				}
				if scenario == "register" && stats["challenges"] != 0 {
					t.Fatalf("unexpected challenge: %v", stats)
				}
			})
		}
	}
}
