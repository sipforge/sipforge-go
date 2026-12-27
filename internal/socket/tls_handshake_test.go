package socket

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var handshakeLoopback = netip.MustParseAddrPort("127.0.0.1:0")

type handshakeEvent struct {
	attempt *TLSAttempt
	result  TLSResult
}

func handshakeManager(t *testing.T, verifyLimit int) (*IOService, *TLSHandshakes) {
	t.Helper()
	return handshakeManagerWithLimits(t, IOLimits{Registrations: 32, Operations: 32, Bytes: 1 << 20}, verifyLimit)
}

func handshakeManagerWithLimits(t *testing.T, limits IOLimits, verifyLimit int) (*IOService, *TLSHandshakes) {
	t.Helper()
	svc, err := NewIOService(limits, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := svc.Close(); err != nil {
			t.Errorf("TLS cleanup: %v", err)
		}
		realAwait(t, svc.Done())
	})
	manager, err := NewTLSHandshakes(svc, verifyLimit)
	if err != nil || manager == nil {
		t.Fatalf("NewTLSHandshakes = %v, %v", manager, err)
	}
	return svc, manager
}

func handshakeServer(t *testing.T, manager *TLSHandshakes, options TLSServerOptions) *TLSListener {
	t.Helper()
	policy, err := NewTLSServerPolicy(options)
	if err != nil {
		t.Fatal(err)
	}
	return handshakeListen(t, manager, policy)
}

func handshakeListen(t *testing.T, manager *TLSHandshakes, policy *TLSServerPolicy) *TLSListener {
	t.Helper()
	listener, err := manager.Listen(policy, "tcp4", handshakeLoopback)
	if err != nil || listener == nil {
		t.Fatalf("Listen = %v, %v", listener, err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if addr := listener.Addr(); addr.Addr() != handshakeLoopback.Addr() || addr.Port() == 0 {
		t.Fatalf("TLS listener bound %v", addr)
	}
	return listener
}

func handshakeClient(t *testing.T, options TLSClientOptions) *TLSClientPolicy {
	t.Helper()
	if nativeTLSVerificationRequired() && options.ServerName == "" {
		if id, ok := parseTLSIdentity(options.ExpectedIdentity); ok && !id.ip.IsValid() {
			options.ServerName = options.ExpectedIdentity
		}
	}
	policy, err := NewTLSClientPolicy(options)
	if err != nil || policy == nil {
		t.Fatalf("NewTLSClientPolicy = %v, %v", policy, err)
	}
	return policy
}

func handshakeCallback(dst chan<- handshakeEvent) TLSCompletion {
	return func(attempt *TLSAttempt, result TLSResult) { dst <- handshakeEvent{attempt, result} }
}

func handshakeAccept(t *testing.T, listener *TLSListener, ctx context.Context) (*TLSAttempt, <-chan handshakeEvent) {
	t.Helper()
	queue := make(chan handshakeEvent, 4)
	attempt, result, pending, err := listener.Accept(ctx, IOAsync, handshakeCallback(queue))
	if err != nil || attempt == nil || !pending || result.Stream != nil || result.Err != nil {
		t.Fatalf("async Accept = %v, %+v, %t, %v", attempt, result, pending, err)
	}
	return attempt, queue
}

func handshakeDial(t *testing.T, manager *TLSHandshakes, policy *TLSClientPolicy, target netip.AddrPort, ctx context.Context) (*TLSAttempt, <-chan handshakeEvent) {
	t.Helper()
	queue := make(chan handshakeEvent, 4)
	attempt, result, pending, err := manager.Dial(ctx, policy, "tcp4", target, handshakeLoopback, IOAsync, handshakeCallback(queue))
	if err != nil || attempt == nil || !pending || result.Stream != nil || result.Err != nil {
		t.Fatalf("async Dial = %v, %+v, %t, %v", attempt, result, pending, err)
	}
	return attempt, queue
}

func handshakeOutcome(t *testing.T, attempt *TLSAttempt, queue <-chan handshakeEvent) TLSResult {
	t.Helper()
	event, ok := realAwait(t, queue)
	if !ok || event.attempt != attempt || attempt.Info().AttemptID == 0 {
		t.Fatalf("TLS completion = %+v, want attempt %p with assigned ID", event, attempt)
	}
	if attempt.Cancel() {
		t.Fatal("terminal TLS attempt allowed cancellation")
	}
	registerHandshakenStream(t, event.result.Stream)
	return event.result
}

func registerHandshakenStream(t *testing.T, stream *TLSStream) {
	t.Helper()
	if stream != nil {
		t.Cleanup(func() { _ = stream.Close() })
	}
}

func handshakeNoEvent(t *testing.T, events <-chan handshakeEvent) {
	t.Helper()
	select {
	case ev := <-events:
		registerHandshakenStream(t, ev.result.Stream)
		t.Fatalf("unexpected TLS completion %+v", ev)
	default:
	}
}

func handshakeContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), asyncTestTimeout)
	t.Cleanup(cancel)
	return ctx
}

func handshakeRequireSuccess(t *testing.T, r TLSResult) *TLSStream {
	t.Helper()
	if r.Err != nil || r.Stream == nil || !r.Stream.Info().Established {
		t.Fatalf("local TLS result was not an established stream: %+v", r)
	}
	return r.Stream
}

func handshakeRequireFailure(t *testing.T, attempt *TLSAttempt, r TLSResult, want TLSVerificationStatus) {
	t.Helper()
	info := attempt.Info()
	if r.Err == nil || r.Stream != nil || info.Established {
		t.Fatalf("failed TLS attempt acquired a stream or lost its error: %+v, info %+v", r, info)
	}
	if want != 0 {
		var diagnostic *TLSVerificationError
		if !errors.As(r.Err, &diagnostic) || diagnostic.Status&want != want || info.Verification&want != want || diagnostic.Err == nil || !errors.Is(r.Err, diagnostic.Err) {
			t.Fatalf("TLS failure %v does not expose diagnosis %v (attempt flags %v)", r.Err, want, info.Verification)
		}
	}
}

func TestTLSHandshakeNegotiationAndIndependentStreamOwnership(t *testing.T) {
	ca := newHandshakeCA(t, "loopback root")
	for _, tc := range []struct {
		name       string
		mode       IOMode
		options    TLSOptions
		negotiated uint16
	}{
		{"TLS 1.2 inline", IOInline, tls12HandshakeOptions(), tls.VersionTLS12},
		{"TLS 1.3 async within default range", IOAsync, TLSOptions{}, tls.VersionTLS13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, manager := handshakeManager(t, 2)
			credential := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "loopback server", []string{handshakeReference}, nil)
			server, err := NewTLSServerPolicy(TLSServerOptions{TLSOptions: tc.options, Certificate: credential})
			if err != nil {
				t.Fatal(err)
			}
			clear(credential.Certificate[0]) // Owned policy must serve its initial DER.
			listener := handshakeListen(t, manager, server)
			client := handshakeClient(t, TLSClientOptions{TLSOptions: tc.options, ExpectedIdentity: "VOICE.EXAMPLE.TEST", Roots: ca.roots()})
			ctx := handshakeContext(t)
			serverAttempt, accepts := handshakeAccept(t, listener, ctx)
			if got := serverAttempt.Info(); got.Established || got.AttemptID == 0 || got.Role != TLSRoleServer {
				t.Fatalf("waiting listener attempt published a stream or lost identity: %+v", got)
			}
			clientEvents := make(chan handshakeEvent, 4)
			clientAttempt, dial, pending, err := manager.Dial(ctx, client, "tcp4", listener.Addr(), handshakeLoopback, tc.mode, handshakeCallback(clientEvents))
			if err != nil || clientAttempt == nil || pending != (tc.mode == IOAsync) {
				t.Fatalf("Dial = %v, %+v, %t, %v", clientAttempt, dial, pending, err)
			}
			if pending {
				dial = handshakeOutcome(t, clientAttempt, clientEvents)
			} else {
				registerHandshakenStream(t, dial.Stream)
			}
			clientStream := handshakeRequireSuccess(t, dial)
			serverStream := handshakeRequireSuccess(t, handshakeOutcome(t, serverAttempt, accepts))
			ci, si := clientStream.Info(), serverStream.Info()
			if ci.AttemptID == 0 || si.AttemptID == 0 || ci.AttemptID == si.AttemptID ||
				ci.AttemptID != clientAttempt.Info().AttemptID || si.AttemptID != serverAttempt.Info().AttemptID ||
				ci.Role != TLSRoleClient || si.Role != TLSRoleServer || ci.Local != si.Peer || ci.Peer != si.Local || si.Local != listener.Addr() ||
				ci.Local.Addr() != handshakeLoopback.Addr() || ci.Local.Port() == 0 || ci.Local.Port() == si.Local.Port() {
				t.Fatalf("independent TLS endpoint information = client %+v, server %+v", ci, si)
			}
			wantMax := tls.VersionTLS13
			if tc.negotiated == tls.VersionTLS12 {
				wantMax = tls.VersionTLS12
			}
			if ci.Version != tc.negotiated || si.Version != ci.Version || ci.MinVersion != tls.VersionTLS12 || ci.MaxVersion != uint16(wantMax) ||
				si.MinVersion != ci.MinVersion || si.MaxVersion != ci.MaxVersion || ci.CipherSuite == 0 || ci.CipherSuite != si.CipherSuite ||
				(tc.negotiated == tls.VersionTLS12 && ci.CipherSuite != handshakeCipher) {
				t.Fatalf("TLS configuration and negotiated state = client %+v, server %+v", ci, si)
			}
			if ci.HandshakeTimeout != 10*time.Second || si.HandshakeTimeout != ci.HandshakeTimeout ||
				ci.PartialWrites || si.PartialWrites || ci.CallbackPolicy != SerialActiveCallbacks || si.CallbackPolicy != SerialActiveCallbacks {
				t.Fatalf("TLS default deadline or effective whole-data policy = client %+v, server %+v", ci, si)
			}
			if ci.PeerCertificate == nil || !slices.Equal(ci.PeerCertificate.DNSNames, []string{handshakeReference}) || ci.LocalCertificate != nil ||
				si.PeerCertificate != nil || si.LocalCertificate == nil || ci.Verification != 0 || si.Verification != 0 {
				t.Fatalf("trust-only certificate snapshots = client %+v, server %+v", ci, si)
			}
			ci.PeerCertificate.DNSNames[0] = "caller mutation"
			if got := clientAttempt.Info().PeerCertificate.DNSNames[0]; got != handshakeReference {
				t.Fatalf("certificate SAN alias escaped snapshot: %q", got)
			}
			if clientStream.active.concurrent || serverStream.active.concurrent ||
				clientStream.active.reg == serverStream.active.reg || serverStream.active.reg == listener.reg {
				t.Fatal("whole-data callback policy or independent stream registration was lost")
			}
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			realAwait(t, listener.Done())
			for _, stream := range []*TLSStream{clientStream, serverStream} {
				select {
				case <-stream.Done():
					t.Fatal("listener retirement also retired an independently owned stream")
				default:
				}
				if err := stream.Close(); err != nil {
					t.Fatal(err)
				}
				realAwait(t, stream.Done())
			}
			handshakeNoEvent(t, accepts)
			handshakeNoEvent(t, clientEvents)
			svc.mu.Lock()
			registrations, ops := len(svc.registrations), svc.operations
			svc.mu.Unlock()
			if registrations != 0 || ops != 0 {
				t.Fatalf("retired TLS objects left %d registrations and %d operations", registrations, ops)
			}
		})
	}
}

func TestTLSHandshakeAcceptRegistrationCapacityDoesNotPublishStream(t *testing.T) {
	ca := newHandshakeCA(t, "registration capacity root")
	svc, manager := handshakeManagerWithLimits(t, IOLimits{Registrations: 2, Operations: 3, Bytes: 4096}, 1)
	options := tls12HandshakeOptions()
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "local server", []string{handshakeReference}, nil)
	listener := handshakeServer(t, manager, TLSServerOptions{TLSOptions: options, Certificate: cert})
	policy := handshakeClient(t, TLSClientOptions{TLSOptions: options, ExpectedIdentity: handshakeReference, Roots: ca.roots()})
	ctx := handshakeContext(t)
	server, accepts := handshakeAccept(t, listener, ctx)
	client, dials := handshakeDial(t, manager, policy, listener.Addr(), ctx)
	peer := handshakeRequireSuccess(t, handshakeOutcome(t, client, dials))
	failed := handshakeOutcome(t, server, accepts)
	handshakeRequireFailure(t, server, failed, 0)
	if server.Info().Version != tls.VersionTLS12 || !failed.CapacityExceeded || !strings.Contains(failed.Err.Error(), "registration capacity") {
		t.Fatalf("accept registration failed without reporting completed negotiation and capacity: %+v, %v", server.Info(), failed.Err)
	}
	if err := peer.conn.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	var data [1]byte
	n, err := peer.conn.Read(data[:])
	var timedOut net.Error
	if n != 0 || err == nil || errors.As(err, &timedOut) && timedOut.Timeout() {
		t.Fatalf("failed accept left raw TCP running: read %d, %v", n, err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	realAwait(t, listener.Done())
	realAwait(t, peer.Done())
	svc.mu.Lock()
	registrations, operations := len(svc.registrations), svc.operations
	svc.mu.Unlock()
	if registrations != 0 || operations != 0 {
		t.Fatalf("registration refusal left %d registrations and %d operations", registrations, operations)
	}
}

func TestTLSHandshakeDNSIPAndSNI(t *testing.T) {
	ca := newHandshakeCA(t, "identity root")
	for _, tc := range []struct {
		name, reference, sni, wantSNI, commonName string
		names                                     []string
		ips                                       []net.IP
		match                                     bool
	}{
		{"case-insensitive DNS with independent SNI", "VOICE.EXAMPLE.TEST", "routing.other.test", "routing.other.test", "fallback.invalid", []string{handshakeReference}, nil, true},
		{"IP SAN with no DNS SNI", "127.0.0.1", "192.0.2.7", "", "fallback.invalid", nil, []net.IP{net.IPv4(127, 0, 0, 1).To4()}, true},
		{"IP does not match DNS SAN", "127.0.0.1", "", "", "127.0.0.1", []string{"127.0.0.1"}, nil, false},
		{"wrong IP SAN", "127.0.0.1", "", "", "fallback.invalid", nil, []net.IP{net.IPv4(127, 0, 0, 2).To4()}, false},
		{"IPv4 SAN does not match mapped reference", "::ffff:127.0.0.1", "", "", "fallback.invalid", nil, []net.IP{net.IPv4(127, 0, 0, 1).To4()}, false},
		{"wrong DNS despite matching SNI", "other.example.test", handshakeReference, handshakeReference, "fallback.invalid", []string{handshakeReference}, nil, false},
		{"whole wildcard", "one.example.test", "", "", "fallback.invalid", []string{"*.example.test"}, nil, true},
		{"wildcard rejects multiple labels", "one.two.example.test", "", "", "fallback.invalid", []string{"*.example.test"}, nil, false},
		{"wildcard rejects zero labels", "example.test", "", "", "fallback.invalid", []string{"*.example.test"}, nil, false},
		{"partial wildcard", "abc.example.test", "", "", "fallback.invalid", []string{"a*.example.test"}, nil, false},
		{"wildcard has short suffix", "one.test", "", "", "fallback.invalid", []string{"*.test"}, nil, false},
		{"subject common name alone", handshakeReference, "", "", handshakeReference, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, manager := handshakeManager(t, 2)
			// TLS 1.2 lets the server finish its local exchange before the client
			// applies the independent reference identity policy.
			options := tls12HandshakeOptions()
			cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, tc.commonName, tc.names, tc.ips)
			listener := handshakeServer(t, manager, TLSServerOptions{TLSOptions: options, Certificate: cert})
			sni, wantSNI := tc.sni, tc.wantSNI
			if nativeTLSVerificationRequired() && net.ParseIP(tc.reference) == nil {
				// Native DNS verification requires a matching DNS SNI. The
				// explicit independent-SNI rejections are covered separately.
				sni = strings.ToLower(tc.reference)
				wantSNI = sni
			}
			client := handshakeClient(t, TLSClientOptions{TLSOptions: options, ExpectedIdentity: tc.reference, ServerName: sni, Roots: ca.roots()})
			ctx := handshakeContext(t)
			serverAttempt, accepts := handshakeAccept(t, listener, ctx)
			clientAttempt, dials := handshakeDial(t, manager, client, listener.Addr(), ctx)
			dial := handshakeOutcome(t, clientAttempt, dials)
			server := handshakeOutcome(t, serverAttempt, accepts)
			if tc.match || !nativeTLSVerificationRequired() {
				handshakeRequireSuccess(t, server)
			}
			if got := serverAttempt.Info().ServerName; got != wantSNI {
				t.Fatalf("server observed SNI %q, want %q", got, wantSNI)
			}
			if tc.match {
				ci := handshakeRequireSuccess(t, dial).Info()
				if ci.Verification != 0 || ci.ServerName != wantSNI {
					t.Fatalf("authenticated client info = %+v", ci)
				}
			} else {
				handshakeRequireFailure(t, clientAttempt, dial, TLSVerificationIdentity)
			}
		})
	}
}

func TestTLSHandshakeFIPSNativeVerification(t *testing.T) {
	if !nativeTLSVerificationRequired() {
		t.Skip("requires a restricted native TLS backend profile")
	}
	ca := newHandshakeCA(t, "FIPS loopback root")
	options := tls12HandshakeOptions()
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "FIPS loopback server", []string{handshakeReference}, []net.IP{net.IPv4(127, 0, 0, 1)})
	for _, illegalSNI := range []string{"", "different.example.test"} {
		policy, err := NewTLSClientPolicy(TLSClientOptions{
			TLSOptions: options, ExpectedIdentity: handshakeReference, ServerName: illegalSNI, Roots: ca.roots(),
		})
		if policy != nil || err == nil {
			t.Fatalf("FIPS DNS policy with SNI %q = %v, %v", illegalSNI, policy, err)
		}
	}
	for _, tc := range []struct{ name, reference, sni string }{
		{"matching DNS and SNI", handshakeReference, handshakeReference},
		{"IP reference without SNI", "127.0.0.1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, manager := handshakeManager(t, 1)
			listener := handshakeServer(t, manager, TLSServerOptions{TLSOptions: options, Certificate: cert})
			policy := handshakeClient(t, TLSClientOptions{
				TLSOptions: options, ExpectedIdentity: tc.reference, ServerName: tc.sni, Roots: ca.roots(),
			})
			ctx := handshakeContext(t)
			serverAttempt, accepts := handshakeAccept(t, listener, ctx)
			clientAttempt, dials := handshakeDial(t, manager, policy, listener.Addr(), ctx)
			dial := handshakeRequireSuccess(t, handshakeOutcome(t, clientAttempt, dials))
			server := handshakeRequireSuccess(t, handshakeOutcome(t, serverAttempt, accepts))
			if ci, si := dial.Info(), server.Info(); si.ServerName != tc.sni || ci.Verification != 0 || ci.PeerCertificate == nil {
				t.Fatalf("native FIPS TLS result: client %+v, server %+v", ci, si)
			}
		})
	}
}

func TestTLSHandshakeTrustPolicySnapshotAndBoundedDiagnosticOutput(t *testing.T) {
	ca := newHandshakeCA(t, "server root")
	otherCA := newHandshakeCA(t, "unrelated root")
	_, manager := handshakeManager(t, 2)
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "loopback server", []string{handshakeReference}, nil)
	options := tls12HandshakeOptions()
	roots := otherCA.roots()
	clientOptions := TLSClientOptions{TLSOptions: options, ExpectedIdentity: handshakeReference, Roots: roots}
	oldPolicy := handshakeClient(t, clientOptions)
	roots.AddCert(ca.cert)
	newPolicy := handshakeClient(t, clientOptions)
	for _, tc := range []struct {
		name    string
		policy  *TLSClientPolicy
		trusted bool
	}{
		{"original roots reject", oldPolicy, false},
		{"updated roots allow", newPolicy, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener := handshakeServer(t, manager, TLSServerOptions{TLSOptions: options, Certificate: cert})
			ctx := handshakeContext(t)
			serverAttempt, accepts := handshakeAccept(t, listener, ctx)
			clientAttempt, dials := handshakeDial(t, manager, tc.policy, listener.Addr(), ctx)
			client := handshakeOutcome(t, clientAttempt, dials)
			server := handshakeOutcome(t, serverAttempt, accepts)
			if tc.trusted {
				handshakeRequireSuccess(t, client)
				handshakeRequireSuccess(t, server)
				return
			}
			handshakeRequireFailure(t, clientAttempt, client, TLSVerificationTrust)
			status := clientAttempt.Info().Verification
			if status&TLSVerificationIdentity != 0 {
				t.Fatalf("non-trusted cert with matching name reported an identity mismatch: %v", status)
			}
			messages := []string{"unwritten", "guard"}
			if n := status.Messages(messages[:1]); n != 1 || messages[0] == "unwritten" || messages[0] == "" || messages[1] != "guard" {
				t.Fatalf("bounded trust diagnostics wrote %d messages: %q", n, messages)
			}
			if n := status.Messages(nil); n != 0 {
				t.Fatalf("empty diagnostic output returned %d messages", n)
			}
		})
	}
}

func TestTLSHandshakeVersionMismatch(t *testing.T) {
	ca := newHandshakeCA(t, "version root")
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "version server", []string{handshakeReference}, nil)
	for _, tc := range []struct {
		name string
		mode IOMode
	}{
		{"inline", IOInline},
		{"async", IOAsync},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, manager := handshakeManager(t, 2)
			listener := handshakeServer(t, manager, TLSServerOptions{TLSOptions: TLSOptions{MinVersion: tls.VersionTLS13}, Certificate: cert})
			client := handshakeClient(t, TLSClientOptions{TLSOptions: tls12HandshakeOptions(), ExpectedIdentity: handshakeReference, Roots: ca.roots()})
			ctx := handshakeContext(t)
			serverAttempt, accepts := handshakeAccept(t, listener, ctx)
			dials := make(chan handshakeEvent, 4)
			clientAttempt, dial, pending, err := manager.Dial(ctx, client, "tcp4", listener.Addr(), handshakeLoopback, tc.mode, handshakeCallback(dials))
			registerHandshakenStream(t, dial.Stream)
			if err != nil || clientAttempt == nil || pending != (tc.mode == IOAsync) {
				t.Fatalf("Dial version mismatch = %v, %+v, %t, %v", clientAttempt, dial, pending, err)
			}
			if pending {
				if dial.Err != nil || dial.Stream != nil {
					t.Fatalf("pending Dial returned a local outcome: %+v", dial)
				}
				dial = handshakeOutcome(t, clientAttempt, dials)
			}
			handshakeRequireFailure(t, clientAttempt, dial, 0)
			accept := handshakeOutcome(t, serverAttempt, accepts)
			handshakeRequireFailure(t, serverAttempt, accept, 0)
			handshakeNoEvent(t, dials)
			for _, state := range []TLSInfo{clientAttempt.Info(), serverAttempt.Info()} {
				wantVersion := uint16(tls.VersionTLS12)
				if state.Role == TLSRoleServer {
					wantVersion = tls.VersionTLS13
				}
				if state.MinVersion != wantVersion || state.Version != 0 || state.Verification != 0 {
					t.Fatalf("unnegotiated attempt information %+v", state)
				}
			}
		})
	}
}

func TestTLSHandshakeClientAuthentication(t *testing.T) {
	ca := newHandshakeCA(t, "server authentication root")
	clientCA := newHandshakeCA(t, "client authentication root")
	// Give the untrusted CA the same issuer name so the client selects the
	// certificate requested by the server, which must verify the actual chain.
	otherCA := newHandshakeCA(t, "client authentication root")
	options := tls12HandshakeOptions()
	server := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "mutual TLS server", []string{handshakeReference}, nil)
	trusted := clientCA.issue(t, 3, x509.ExtKeyUsageClientAuth, "trusted client", []string{"client.example.test"}, nil)
	untrusted := otherCA.issue(t, 4, x509.ExtKeyUsageClientAuth, "untrusted client", nil, nil)
	for _, tc := range []struct {
		name                string
		required            bool
		cert                *tls.Certificate
		expectedIdentity    string
		wantSuccess         bool
		wantPeerCertificate bool
	}{
		{"optional no client certificate", false, nil, handshakeReference, true, false},
		{"optional trusted client certificate", false, &trusted, handshakeReference, true, true},
		{"required trusted client certificate", true, &trusted, handshakeReference, true, true},
		{"required absent client certificate", true, nil, handshakeReference, false, false},
		{"required untrusted client certificate", true, &untrusted, handshakeReference, false, false},
		{"wrong server reference prevents client credential disclosure", true, &trusted, "unknown.example.test", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, manager := handshakeManager(t, 2)
			listener := handshakeServer(t, manager, TLSServerOptions{
				TLSOptions: options, Certificate: server, ClientRoots: clientCA.roots(), RequireClientCertificate: tc.required,
			})
			client := handshakeClient(t, TLSClientOptions{
				TLSOptions: options, ExpectedIdentity: tc.expectedIdentity, Roots: ca.roots(), Certificate: tc.cert,
			})
			ctx := handshakeContext(t)
			serverAttempt, accepts := handshakeAccept(t, listener, ctx)
			clientAttempt, dials := handshakeDial(t, manager, client, listener.Addr(), ctx)
			dial := handshakeOutcome(t, clientAttempt, dials)
			accept := handshakeOutcome(t, serverAttempt, accepts)
			if !tc.wantSuccess {
				var want TLSVerificationStatus
				if tc.expectedIdentity != handshakeReference {
					want = TLSVerificationIdentity
				}
				handshakeRequireFailure(t, clientAttempt, dial, want)
				if tc.cert == &untrusted {
					handshakeRequireFailure(t, serverAttempt, accept, TLSVerificationTrust)
					if got := serverAttempt.Info(); got.PeerCertificate == nil {
						t.Fatal("server rejected the attempt before receiving the untrusted client certificate")
					}
				} else {
					handshakeRequireFailure(t, serverAttempt, accept, 0)
				}
				if got := serverAttempt.Info(); got.PeerCertificate != nil && tc.expectedIdentity != handshakeReference {
					t.Fatalf("peer saw client credentials before client authenticated it: %+v", got.PeerCertificate)
				}
				return
			}
			ci := handshakeRequireSuccess(t, dial).Info()
			si := handshakeRequireSuccess(t, accept).Info()
			if (si.PeerCertificate != nil) != tc.wantPeerCertificate || (ci.LocalCertificate != nil) != tc.wantPeerCertificate {
				t.Fatalf("server/client certificate selections = %+v, %+v", si.PeerCertificate, ci.LocalCertificate)
			}
			if tc.wantPeerCertificate && !slices.Equal(si.PeerCertificate.DNSNames, []string{"client.example.test"}) {
				t.Fatalf("server did not preserve the authenticated client identity: %+v", si.PeerCertificate)
			}
		})
	}
}

type handshakeSigningCounter struct {
	crypto.Signer
	signatures atomic.Int32
}

func (s *handshakeSigningCounter) Sign(rand io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	s.signatures.Add(1)
	return s.Signer.Sign(rand, digest, opts)
}

func TestTLSHandshakeClientVerifierGatesCredentialSelection(t *testing.T) {
	ca := newHandshakeCA(t, "credential disclosure root")
	options := tls12HandshakeOptions()
	server := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "authenticated server", []string{handshakeReference}, nil)
	credential := ca.issue(t, 3, x509.ExtKeyUsageClientAuth, "authenticated client", nil, nil)
	key, ok := credential.PrivateKey.(crypto.Signer)
	if !ok {
		t.Fatal("test client key cannot sign")
	}
	veto := errors.New("policy forbids client identity disclosure")
	for _, tc := range []struct {
		name    string
		verdict error
	}{
		{"permit", nil},
		{"veto", veto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, manager := handshakeManager(t, 1)
			listener := handshakeServer(t, manager, TLSServerOptions{
				TLSOptions: options, Certificate: server, ClientRoots: ca.roots(), RequireClientCertificate: true,
			})
			signer := &handshakeSigningCounter{Signer: key}
			cert := credential
			cert.PrivateKey = signer
			type verification struct {
				info       TLSInfo
				signatures int32
			}
			checked := make(chan verification, 1)
			client := handshakeClient(t, TLSClientOptions{
				TLSOptions: options, ExpectedIdentity: handshakeReference, Roots: ca.roots(), Certificate: &cert,
				Verify: func(_ context.Context, info TLSInfo) error {
					checked <- verification{info, signer.signatures.Load()}
					return tc.verdict
				},
			})
			ctx := handshakeContext(t)
			serverAttempt, accepts := handshakeAccept(t, listener, ctx)
			clientAttempt, dials := handshakeDial(t, manager, client, listener.Addr(), ctx)
			dial := handshakeOutcome(t, clientAttempt, dials)
			accept := handshakeOutcome(t, serverAttempt, accepts)
			observed, ok := realAwait(t, checked)
			if !ok || observed.info.Established || observed.info.PeerCertificate == nil || observed.info.AttemptID != clientAttempt.Info().AttemptID || observed.signatures != 0 {
				t.Fatalf("credentialed client was signed before verification: %+v", observed)
			}
			if tc.verdict != nil {
				handshakeRequireFailure(t, clientAttempt, dial, TLSVerificationApplication)
				handshakeRequireFailure(t, serverAttempt, accept, 0)
				if signer.signatures.Load() != 0 || !errors.Is(dial.Err, veto) || serverAttempt.Info().PeerCertificate != nil {
					t.Fatalf("vetoed client identity was used or error cause was lost: %v", dial.Err)
				}
				return
			}
			handshakeRequireSuccess(t, dial)
			si := handshakeRequireSuccess(t, accept).Info()
			if signer.signatures.Load() == 0 || si.PeerCertificate == nil {
				t.Fatal("permitting verification did not complete client authentication")
			}
		})
	}
}

func waitHandshakeCondition(t *testing.T, message string, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(asyncTestTimeout)
	defer deadline.Stop()
	for !ready() {
		select {
		case <-deadline.C:
			t.Fatal(message)
		default:
			runtime.Gosched()
		}
	}
}

func TestTLSHandshakeCanceledVerificationKeepsItsCapacity(t *testing.T) {
	ca := newHandshakeCA(t, "verification root")
	_, manager := handshakeManager(t, 1)
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "verification server", []string{handshakeReference}, nil)
	serverOptions := TLSServerOptions{TLSOptions: tls12HandshakeOptions(), Certificate: cert}
	entered := make(chan TLSInfo, 1)
	cancelSeen := make(chan error, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	client := handshakeClient(t, TLSClientOptions{
		TLSOptions: tls12HandshakeOptions(), ExpectedIdentity: handshakeReference, Roots: ca.roots(),
		Verify: func(ctx context.Context, info TLSInfo) error {
			entered <- info
			<-ctx.Done()
			cancelSeen <- context.Cause(ctx)
			<-release
			return nil // Success after cancellation must have no effect.
		},
	})
	ctx := handshakeContext(t)
	listener := handshakeServer(t, manager, serverOptions)
	serverAttempt, accepts := handshakeAccept(t, listener, ctx)
	clientAttempt, dials := handshakeDial(t, manager, client, listener.Addr(), ctx)
	verifier, ok := realAwait(t, entered)
	pending := clientAttempt.Info()
	if !ok || verifier.Role != TLSRoleClient || verifier.Established || verifier.PeerCertificate == nil ||
		verifier.Version != tls.VersionTLS12 || verifier.Verification != 0 || verifier.AttemptID == 0 ||
		pending.Established || pending.AttemptID != verifier.AttemptID || pending.Peer != listener.Addr() {
		t.Fatalf("verification snapshot or pending info = %+v, %+v", verifier, pending)
	}
	verifier.PeerCertificate.DNSNames[0] = "caller mutation"
	handshakeNoEvent(t, dials)
	if !clientAttempt.Cancel() || clientAttempt.Cancel() {
		t.Fatal("TLS attempt cancellation did not claim exactly once")
	}
	canceled := handshakeOutcome(t, clientAttempt, dials)
	handshakeRequireFailure(t, clientAttempt, canceled, 0)
	if !errors.Is(canceled.Err, context.Canceled) || canceled.CapacityExceeded || clientAttempt.Info().Verification != 0 {
		t.Fatalf("canceled attempt result = %+v, verification flags %v", canceled, clientAttempt.Info().Verification)
	}
	if got, _ := realAwait(t, cancelSeen); !errors.Is(got, context.Canceled) {
		t.Fatalf("verifier observed cancellation cause %v", got)
	}
	if terminal := clientAttempt.Info(); terminal.AttemptID != verifier.AttemptID || terminal.Established ||
		terminal.PeerCertificate == nil || terminal.PeerCertificate.DNSNames[0] != handshakeReference {
		t.Fatalf("terminal attempt lost identity or shared verification snapshot: %+v", terminal)
	}
	_ = handshakeOutcome(t, serverAttempt, accepts)

	veto := errors.Join(errors.New("controlled application veto"), ErrIOCapacity)
	tenured := make(chan TLSInfo, 1)
	try := func(policy *TLSClientPolicy) (*TLSAttempt, TLSResult) {
		listener := handshakeServer(t, manager, serverOptions)
		serverAttempt, accepts := handshakeAccept(t, listener, ctx)
		attempt, events := handshakeDial(t, manager, policy, listener.Addr(), ctx)
		result := handshakeOutcome(t, attempt, events)
		_ = handshakeOutcome(t, serverAttempt, accepts)
		return attempt, result
	}
	makeClient := func(verdict error) *TLSClientPolicy {
		return handshakeClient(t, TLSClientOptions{
			TLSOptions: tls12HandshakeOptions(), ExpectedIdentity: handshakeReference, Roots: ca.roots(),
			Verify: func(_ context.Context, info TLSInfo) error {
				tenured <- info
				return verdict
			},
		})
	}
	vetoing := makeClient(veto)
	blocked, result := try(vetoing)
	handshakeRequireFailure(t, blocked, result, 0)
	if !result.CapacityExceeded || !errors.Is(result.Err, errTLSVerificationCapacity) || blocked.Info().Verification != 0 {
		t.Fatalf("verification work admitted while prior callback still held capacity: %v", result.Err)
	}
	select {
	case misplaced := <-tenured:
		t.Fatalf("verification callback started despite exhausted capacity: %+v", misplaced)
	default:
	}

	unblock()
	waitHandshakeCondition(t, "late TLS verifier did not release its slot", func() bool { return len(manager.verification) == 0 })
	handshakeNoEvent(t, dials)
	if terminal := clientAttempt.Info(); terminal.Established || terminal.AttemptID != verifier.AttemptID {
		t.Fatalf("late success replaced cancellation: %+v", terminal)
	}
	denied, result := try(vetoing)
	handshakeRequireFailure(t, denied, result, TLSVerificationApplication)
	if result.CapacityExceeded || !errors.Is(result.Err, veto) {
		t.Fatalf("application veto cause lost: %v", result.Err)
	}
	deniedInfo, _ := realAwait(t, tenured)
	if deniedInfo.Established || deniedInfo.Verification != 0 || deniedInfo.AttemptID != denied.Info().AttemptID {
		t.Fatalf("vetoing callback snapshot = %+v", deniedInfo)
	}
	accepted, result := try(makeClient(nil))
	handshakeRequireSuccess(t, result)
	acceptedInfo, _ := realAwait(t, tenured)
	if acceptedInfo.Established || acceptedInfo.AttemptID != accepted.Info().AttemptID || acceptedInfo.AttemptID == deniedInfo.AttemptID {
		t.Fatalf("successful callback snapshot = %+v", acceptedInfo)
	}
}

func TestTLSHandshakeOwnsDeadlineAndClosesHalfNegotiatedTCP(t *testing.T) {
	ca := newHandshakeCA(t, "deadline root")
	_, manager := handshakeManager(t, 1)
	peer := asyncTCP(t)
	if err := peer.SetDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	options := tls12HandshakeOptions()
	options.HandshakeTimeout = 250 * time.Millisecond
	client := handshakeClient(t, TLSClientOptions{TLSOptions: options, ExpectedIdentity: handshakeReference, Roots: ca.roots()})
	attempt, dials := handshakeDial(t, manager, client, asyncTCPAddr(peer), handshakeContext(t))
	accepted, err := peer.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	if err := accepted.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	var record [1]byte
	if n, err := accepted.Read(record[:]); n != 1 || err != nil || record[0] != 22 {
		t.Fatalf("expected TLS handshake record from connected client: %d %v %v", n, record, err)
	}
	result := handshakeOutcome(t, attempt, dials)
	handshakeRequireFailure(t, attempt, result, 0)
	if !errors.Is(result.Err, context.DeadlineExceeded) || attempt.Info().HandshakeTimeout != options.HandshakeTimeout {
		t.Fatalf("owned handshake timeout result = %v, info %+v", result.Err, attempt.Info())
	}
	buf := make([]byte, 4096)
	for {
		if _, err := accepted.Read(buf); err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				t.Fatalf("timed-out TLS attempt left its local raw TCP open: %v", err)
			}
			break
		}
	}
	handshakeNoEvent(t, dials)
}

func TestTLSHandshakeListenerCancellationAndReuse(t *testing.T) {
	ca := newHandshakeCA(t, "cancel root")
	svc, manager := handshakeManager(t, 1)
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "cancellation server", []string{handshakeReference}, nil)
	listener := handshakeServer(t, manager, TLSServerOptions{Certificate: cert})
	ctx := handshakeContext(t)
	attempt, callbacks := handshakeAccept(t, listener, ctx)
	refused := make(chan handshakeEvent, 1)
	if another, result, pending, err := listener.Accept(ctx, IOAsync, handshakeCallback(refused)); pending || err == nil || result.Stream != nil {
		t.Fatalf("concurrent accept admitted: %v %+v %t %v", another, result, pending, err)
	}
	if !attempt.Cancel() {
		t.Fatal("pending accept rejected cancellation")
	}
	result := handshakeOutcome(t, attempt, callbacks)
	handshakeRequireFailure(t, attempt, result, 0)
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("accept cancellation = %v", result.Err)
	}
	waitHandshakeCondition(t, "prior accept did not retire", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.operations == 0
	})

	next, completions := handshakeAccept(t, listener, ctx)
	if next.Info().AttemptID == attempt.Info().AttemptID {
		t.Fatal("subsequent accept reused attempt identity")
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	result = handshakeOutcome(t, next, completions)
	handshakeRequireFailure(t, next, result, 0)
	if !errors.Is(result.Err, net.ErrClosed) {
		t.Fatalf("listener retirement cancellation = %v", result.Err)
	}
	realAwait(t, listener.Done())
	handshakeNoEvent(t, callbacks)
	handshakeNoEvent(t, completions)
	handshakeNoEvent(t, refused)
}

func TestTLSHandshakeServiceCloseWhileServerVerifierRuns(t *testing.T) {
	ca := newHandshakeCA(t, "shutdown root")
	svc, manager := handshakeManager(t, 1)
	options := tls12HandshakeOptions()
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "shutdown server", []string{handshakeReference}, nil)
	entered := make(chan TLSInfo, 1)
	canceled := make(chan error, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	listener := handshakeServer(t, manager, TLSServerOptions{
		TLSOptions:  options,
		Certificate: cert,
		Verify: func(ctx context.Context, info TLSInfo) error {
			entered <- info
			<-ctx.Done()
			canceled <- context.Cause(ctx)
			<-release
			return nil
		},
	})
	policy := handshakeClient(t, TLSClientOptions{TLSOptions: options, ExpectedIdentity: handshakeReference, Roots: ca.roots()})
	ctx := handshakeContext(t)
	server, accepts := handshakeAccept(t, listener, ctx)
	client, dials := handshakeDial(t, manager, policy, listener.Addr(), ctx)
	info, ok := realAwait(t, entered)
	if !ok || info.Established || info.Role != TLSRoleServer || info.AttemptID != server.Info().AttemptID || info.LocalCertificate == nil {
		t.Fatalf("server verifier received %+v", info)
	}
	peer := handshakeRequireSuccess(t, handshakeOutcome(t, client, dials))
	handshakeNoEvent(t, accepts)
	closed := make(chan error, 1)
	go func() { closed <- svc.Close() }()
	result := handshakeOutcome(t, server, accepts)
	handshakeRequireFailure(t, server, result, 0)
	if err, _ := realAwait(t, closed); err != nil {
		t.Fatal(err)
	}
	if cause, _ := realAwait(t, canceled); !errors.Is(cause, net.ErrClosed) || !errors.Is(result.Err, net.ErrClosed) {
		t.Fatalf("closing I/O service: verifier canceled with %v, accept result %v", cause, result.Err)
	}
	realAwait(t, listener.Done())
	realAwait(t, peer.Done())
	realAwait(t, svc.Done())
	if len(manager.verification) != 1 {
		t.Fatal("service retirement released the outstanding verifier before its return")
	}
	unblock()
	waitHandshakeCondition(t, "late server verifier did not release its slot", func() bool { return len(manager.verification) == 0 })
	handshakeNoEvent(t, accepts)
}

func TestTLSHandshakeAcceptRearmsInlineFromSerialCompletion(t *testing.T) {
	ca := newHandshakeCA(t, "reentrant accept root")
	_, manager := handshakeManager(t, 1)
	options := tls12HandshakeOptions()
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "reentrant accept server", []string{handshakeReference}, nil)
	listener := handshakeServer(t, manager, TLSServerOptions{TLSOptions: options, Certificate: cert})
	policy := handshakeClient(t, TLSClientOptions{TLSOptions: options, ExpectedIdentity: handshakeReference, Roots: ca.roots()})
	ctx := handshakeContext(t)
	type rearmEvent struct {
		attempt *TLSAttempt
		result  TLSResult
		pending bool
		err     error
	}
	original := make(chan handshakeEvent, 1)
	trigger := make(chan struct{})
	finish := make(chan rearmEvent, 1)
	unexpected := make(chan handshakeEvent, 1)
	unblock := sync.OnceFunc(func() { close(trigger) })
	defer unblock()
	server, result, pending, err := listener.Accept(ctx, IOAsync, func(first *TLSAttempt, firstResult TLSResult) {
		original <- handshakeEvent{first, firstResult}
		<-trigger
		attempt, result, pending, err := listener.Accept(ctx, IOInline, handshakeCallback(unexpected))
		finish <- rearmEvent{attempt, result, pending, err}
	})
	if err != nil || !pending || server == nil || result.Stream != nil || result.Err != nil {
		t.Fatalf("initial asynchronous Accept = %v, %+v, %t, %v", server, result, pending, err)
	}
	client, dials := handshakeDial(t, manager, policy, listener.Addr(), ctx)
	firstServer := handshakeRequireSuccess(t, handshakeOutcome(t, server, original))
	handshakeRequireSuccess(t, handshakeOutcome(t, client, dials))

	// Queue a distinct raw TCP connection before releasing the first completion.
	// The standard TLS client presents a fresh handshake over that connection.
	raw, err := DialTCP(ctx, true, "tcp4", listener.Addr(), handshakeLoopback)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	secondClient := tls.Client(raw, &tls.Config{
		MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12,
		CipherSuites: []uint16{handshakeCipher}, RootCAs: ca.roots(), ServerName: handshakeReference,
	})
	peerResult := make(chan error, 1)
	go func() { peerResult <- secondClient.HandshakeContext(ctx) }()
	unblock()
	accepted, ok := realAwait(t, finish)
	registerHandshakenStream(t, accepted.result.Stream)
	if !ok || accepted.attempt == nil || accepted.pending || accepted.err != nil {
		t.Fatalf("reentrant inline Accept = %+v", accepted)
	}
	if peerErr, ok := realAwait(t, peerResult); !ok || peerErr != nil {
		t.Fatalf("second loopback client handshake = %v", peerErr)
	}
	secondServer := handshakeRequireSuccess(t, accepted.result)
	if secondServer == firstServer || secondServer.Info().AttemptID != accepted.attempt.Info().AttemptID ||
		secondServer.Info().AttemptID == firstServer.Info().AttemptID || secondServer.Info().Peer == firstServer.Info().Peer {
		t.Fatal("inline accept did not identify a distinct attempt and peer")
	}
	handshakeNoEvent(t, unexpected)
}
