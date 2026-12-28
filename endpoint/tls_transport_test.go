package endpoint

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

const sipTLSIdentity = "voice.sip.example.test"
const sipTLSSecondIdentity = "other.sip.example.test"
const sipTLSCipher = tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256

type sipTLSAuthority struct {
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
}

func newSIPTLSAuthority(t *testing.T, subject string) sipTLSAuthority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: subject},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return sipTLSAuthority{cert, key}
}

func (ca sipTLSAuthority) trust() *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AddCert(ca.certificate)
	return roots
}

func (ca sipTLSAuthority) issue(t *testing.T, serial int64, usage x509.ExtKeyUsage, names ...string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "local SIP TLS fixture"},
		NotBefore: ca.certificate.NotBefore, NotAfter: ca.certificate.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}, DNSNames: names,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.certificate, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}
}

func sipTLSVersionOptions(version uint16) TLSOptions {
	options := TLSOptions{MinVersion: version, MaxVersion: version}
	if version == tls.VersionTLS12 {
		options.CipherSuites = []uint16{sipTLSCipher}
	}
	return options
}

func sipTLSClientPolicy(t *testing.T, ca sipTLSAuthority, options TLSClientOptions) *TLSClientPolicy {
	t.Helper()
	if options.ExpectedIdentity == "" {
		options.ExpectedIdentity = sipTLSIdentity
	}
	if options.ServerName == "" {
		options.ServerName = options.ExpectedIdentity // Required by native verification profiles.
	}
	if options.Roots == nil {
		options.Roots = ca.trust()
	}
	policy, err := NewTLSClientPolicy(options)
	if policy == nil || err != nil {
		t.Fatalf("NewTLSClientPolicy = %v, %v", policy, err)
	}
	return policy
}

func startEndpointTLSTest(t *testing.T, e *Endpoint, bind netip.AddrPort, options TLSListenerOptions) *TLSListener {
	t.Helper()
	l, err := e.StartTLS(bind, options)
	if l == nil || err != nil {
		t.Fatalf("StartTLS(%v) = %v, %v", bind, l, err)
	}
	return l
}

type sipTLSStateObservation struct {
	transport *Transport
	event     TransportStateEvent
	stream    StreamInfo
	known     bool
	tls       TLSInfo
	hasTLS    bool
	at        time.Time
	local     netip.AddrPort
	published PublishedAddress
}

func observeSIPTLSState(events chan<- sipTLSStateObservation) func(*Transport, TransportStateEvent) {
	return func(tr *Transport, event TransportStateEvent) {
		stream, known := tr.StreamInfo()
		tlsInfo, hasTLS := tr.TLSInfo()
		events <- sipTLSStateObservation{
			transport: tr, event: event, stream: stream, known: known, tls: tlsInfo, hasTLS: hasTLS,
			at: time.Now(), local: tr.LocalAddr(), published: tr.PublishedAddr(),
		}
	}
}

func requireSIPTLSState(t *testing.T, events <-chan sipTLSStateObservation, expected TransportStateEvent, direction StreamDirection) sipTLSStateObservation {
	t.Helper()
	got := endpointAwait(t, events)
	if got.transport == nil || !got.known || !got.hasTLS || got.event != expected || got.stream.Direction != direction {
		t.Fatalf("TLS state event = %+v; want state event %v direction %v", got, expected, direction)
	}
	return got
}

func requireSIPTLSConnected(t *testing.T, observation sipTLSStateObservation, peer netip.AddrPort, version uint16, role TLSRole) {
	t.Helper()
	state := observation.tls
	if observation.stream.State != StreamConnected || observation.stream.Err != nil || observation.stream.Peer != peer || !state.Established || state.AttemptID == 0 ||
		state.Role != role || state.Peer != peer || state.Local != observation.local || state.MinVersion != version || state.MaxVersion != version ||
		state.Version != version || state.CipherSuite == 0 || state.Verification != 0 {
		t.Fatalf("TLS connected snapshots: peer %v, want version %x role %v; got stream %+v, TLS %+v", peer, version, role, observation.stream, state)
	}
	if version == tls.VersionTLS12 && (state.CipherSuite != sipTLSCipher || !slices.Equal(state.CipherSuites, []uint16{sipTLSCipher})) {
		t.Fatalf("TLS 1.2 configured/negotiated suites = %v and %#x", state.CipherSuites, state.CipherSuite)
	}
}

func preparedEndpointTLS(t *testing.T, e *Endpoint, id string) *SendContext {
	t.Helper()
	out := preparedEndpointTCP(t, e, id)
	index, _, ok := out.Message().FindHeaderByType(sip.HeaderVia, 0)
	if !ok {
		t.Fatal("TLS fixture request has no Via")
	}
	via := preparationHeader(t, "Via", []byte("SIP/2.0/TLS 192.0.2.9:5071;branch=z9hG4bK-tls"))
	if err := out.Message().ReplaceHeader(index, via); err != nil {
		t.Fatal(err)
	}
	return out
}

func awaitSIPTLSWriterIdle(t *testing.T, e *Endpoint, tr *Transport) {
	t.Helper()
	deadline := time.NewTimer(endpointTestWait)
	defer deadline.Stop()
	for {
		e.mu.Lock()
		stream := tr.state.stream
		ready := stream.Phase() == StreamConnected && stream.Ready() && !stream.sends.Writing() && stream.sends.Len() == 0
		e.mu.Unlock()
		if ready {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("authenticated TLS writer did not reach idle state")
		default:
			runtime.Gosched()
		}
	}
}

func sendEndpointTLSInlineTest(t *testing.T, tr *Transport, out *SendContext) []byte {
	t.Helper()
	wire := encodePrepared(t, out.Message())
	done := make(chan TransportSendResult, 1)
	result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, func(_ *SendContext, result TransportSendResult) { done <- result })
	requireLoopInline(t, result, pending, err, wire)
	if out.Message() != nil {
		t.Fatal("inline TLS send did not consume the prepared reference")
	}
	endpointQuiet(t, done)
	return wire
}

func TestEndpointTLSListenerBindAndPublication(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP listener test root")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	for _, tc := range []struct {
		name, network string
		bind          netip.AddrPort
	}{
		{"IPv4", "tcp4", tcpEndpointTestBind},
		{"IPv6", "tcp6", netip.MustParseAddrPort("[::1]:0")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := tcpEndpointRawListener(t, tc.network, tc.bind)
			e := newEndpointTest(t, Config{})
			defer e.Close()
			if tr, err := e.AcquireTLS(probe.Addr().(*net.TCPAddr).AddrPort(), TLSAcquireOptions{}); tr != nil || !errors.Is(err, ErrTransportUnavailable) {
				t.Fatalf("AcquireTLS with no factory and no eligible transport = %v, %v", tr, err)
			}
			server := TLSServerOptions{TLSOptions: sipTLSVersionOptions(tls.VersionTLS12), Certificate: certificate}
			if l, err := e.StartTLS(tc.bind, TLSListenerOptions{Server: server, EstablishTimeout: -time.Second}); l != nil || err == nil {
				t.Fatalf("invalid TLS establish timeout returned %v, %v", l, err)
			}
			implicit := startEndpointTLSTest(t, e, tc.bind, TLSListenerOptions{Server: server})
			local := implicit.LocalAddr()
			if local.Addr() != tc.bind.Addr() || local.Port() == 0 || implicit.PublishedAddr() != (PublishedAddress{Host: local.Addr().String(), Port: local.Port()}) {
				t.Fatalf("implicit TLS bind = %v, publication %+v", local, implicit.PublishedAddr())
			}
			if l, err := e.StartTLS(local, TLSListenerOptions{Server: server}); l != nil || err == nil {
				t.Fatalf("exclusive occupied TLS bind returned %v, %v", l, err)
			}
			published := PublishedAddress{Host: "advertised-tls.example.test", Port: 5091}
			explicit := startEndpointTLSTest(t, e, tc.bind, TLSListenerOptions{Server: server, Published: published})
			other := explicit.LocalAddr()
			if other.Addr() != tc.bind.Addr() || other.Port() == 0 || other == local || explicit.PublishedAddr() != published {
				t.Fatalf("explicit TLS bind = %v, publication %+v", other, explicit.PublishedAddr())
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			for _, bound := range []netip.AddrPort{local, other} {
				// Fresh TCP bind establishes that the TLS listener's underlying
				// socket was closed, independently of its protocol state.
				_ = tcpEndpointRawListener(t, tc.network, bound)
			}
		})
	}
}

func TestEndpointTLSQueuesUntilAuthenticationThenSendsInline(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP queued TLS test root")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity, sipTLSSecondIdentity)
	for _, tc := range []struct {
		name    string
		version uint16
	}{
		{"TLS 1.2", tls.VersionTLS12},
		{"TLS 1.3", tls.VersionTLS13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newEndpointTest(t, Config{})
			defer server.Close()
			client := newEndpointTest(t, Config{})
			defer client.Close()
			serverFrames, clientFrames := make(chan tcpFrameObservation, 3), make(chan tcpFrameObservation, 3)
			for _, side := range []struct {
				endpoint *Endpoint
				frames   chan<- tcpFrameObservation
			}{{server, serverFrames}, {client, clientFrames}} {
				registerEndpointDispatchTest(t, side.endpoint, Module{Name: "inspect-SIP-over-TLS", ReceiveRequest: func(in *ReceiveContext) bool {
					side.frames <- inspectTCPFrame(in)
					return true
				}})
			}
			serverEvents, clientEvents := make(chan sipTLSStateObservation, 8), make(chan sipTLSStateObservation, 8)
			acceptedHandles := make(chan *Transport, 1)
			checked := make(chan TLSInfo, 1)
			allow := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(allow) })
			defer unblock()
			common := sipTLSVersionOptions(tc.version)
			serverOptions := TLSServerOptions{TLSOptions: common, Certificate: certificate}
			observeServer := observeSIPTLSState(serverEvents)
			l := startEndpointTLSTest(t, server, tcpEndpointTestBind, TLSListenerOptions{Server: serverOptions, StateHandler: func(tr *Transport, event TransportStateEvent) {
				if event == TransportStateConnected {
					acceptedHandles <- tr.Retain()
				}
				observeServer(tr, event)
			}})
			policy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: common, Verify: func(_ context.Context, info TLSInfo) error {
				checked <- info
				<-allow
				return nil
			}})
			published := PublishedAddress{Host: "client-advertised.example.test", Port: 5081}
			factory := startEndpointTLSTest(t, client, tcpEndpointTestBind, TLSListenerOptions{
				Server: serverOptions, DefaultClient: policy, Published: published, StateHandler: observeSIPTLSState(clientEvents),
			})
			peer := l.LocalAddr()
			outbound, err := client.AcquireTLS(peer, TLSAcquireOptions{})
			if err != nil || outbound == nil {
				t.Fatalf("AcquireTLS default factory policy = %v, %v", outbound, err)
			}
			defer outbound.Release()
			verify := endpointAwait(t, checked)
			if verify.Role != TLSRoleClient || verify.Established || verify.AttemptID == 0 || verify.Version != tc.version || verify.Peer != peer ||
				verify.PeerCertificate == nil || verify.Verification != 0 {
				t.Fatalf("pre-establishment TLS verifier snapshot = %+v", verify)
			}
			if stream, ok := outbound.StreamInfo(); !ok || stream.State != StreamConnecting || outbound.LocalAddr().IsValid() {
				t.Fatalf("unverified TLS connector was prematurely published: %+v, local %v", stream, outbound.LocalAddr())
			}
			pendingHold, err := client.AcquireTLS(peer, TLSAcquireOptions{Policy: policy})
			if pendingHold == nil || err != nil || pendingHold == outbound || pendingHold.state != outbound.state {
				t.Fatalf("same-policy acquisition did not reuse pending secure transport: %v, %v", pendingHold, err)
			}
			defer pendingHold.Release()
			serverUp := requireSIPTLSState(t, serverEvents, TransportStateConnected, StreamInbound)
			accepted := endpointAwait(t, acceptedHandles)
			if accepted == nil || accepted == serverUp.transport {
				t.Fatal("connected TLS handler did not acquire an independent transport handle")
			}
			dropAccepted := sync.OnceFunc(accepted.Release)
			defer dropAccepted()
			requireSIPTLSConnected(t, serverUp, verify.Local, tc.version, TLSRoleServer)
			if serverUp.tls.ServerName != sipTLSIdentity || serverUp.tls.LocalCertificate == nil || serverUp.tls.PeerCertificate != nil {
				t.Fatalf("TLS listener local certificates or SNI = %+v", serverUp.tls)
			}
			queued := preparedEndpointTLS(t, client, "queued-before-auth")
			queuedWire := encodePrepared(t, queued.Message())
			completions := make(chan loopSendObservation, 2)
			result, pending, err := outbound.Send(t.Context(), queued, peer, captureLoopCompletion(completions, queued, 19))
			requireLoopPending(t, result, pending, err)
			if queued.Message() != nil {
				t.Fatal("queued TLS send did not transfer its caller reference")
			}
			endpointQuiet(t, clientEvents)
			endpointQuiet(t, serverFrames)
			endpointQuiet(t, completions)
			unblock()
			clientUp := requireSIPTLSState(t, clientEvents, TransportStateConnected, StreamOutbound)
			requireSIPTLSConnected(t, clientUp, peer, tc.version, TLSRoleClient)
			if clientUp.transport.state != outbound.state || clientUp.tls.AttemptID != verify.AttemptID || clientUp.tls.Local != serverUp.tls.Peer ||
				clientUp.tls.Peer != serverUp.tls.Local || clientUp.published != published || clientUp.tls.LocalCertificate != nil ||
				clientUp.tls.PeerCertificate == nil || !slices.Equal(clientUp.tls.PeerCertificate.DNSNames, []string{sipTLSIdentity, sipTLSSecondIdentity}) {
				t.Fatalf("SIP TLS publication or negotiated peer identity = %+v and %+v", clientUp, serverUp)
			}
			clientUp.tls.PeerCertificate.DNSNames[0] = "mutated.test"
			clientUp.tls.CipherSuites = append(clientUp.tls.CipherSuites, 0xffff)
			if info, ok := outbound.TLSInfo(); !ok || info.PeerCertificate.DNSNames[0] != sipTLSIdentity || slices.Contains(info.CipherSuites, 0xffff) {
				t.Fatal("TLS callback did not receive independent negotiation diagnostics")
			}
			completed := endpointAwait(t, completions)
			requireTCPSendObservation(t, completed, queued, clientUp.transport, peer, queuedWire, 19, len(queuedWire), nil)
			defer completed.retained.Release()
			queuedIngress := endpointAwait(t, serverFrames)
			requireTCPFrame(t, queuedIngress, serverUp.transport, StreamInbound, verify.Local, queuedWire, []byte{'s', 0, 'p', 0}, "queued-before-auth")
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
			if err := factory.Close(); err != nil {
				t.Fatal(err)
			}
			if tr, err := server.AcquireTLS(verify.Local, TLSAcquireOptions{Policy: policy, Selected: accepted}); tr != nil || err == nil {
				t.Fatalf("outbound authentication incorrectly reused an accepted TLS transport: %v, %v", tr, err)
			}
			awaitSIPTLSWriterIdle(t, client, outbound)
			after := preparedEndpointTLS(t, client, "authenticated-inline")
			wire := sendEndpointTLSInlineTest(t, outbound, after)
			requireTCPFrame(t, endpointAwait(t, serverFrames), serverUp.transport, StreamInbound, verify.Local, wire, []byte{'s', 0, 'p', 0}, "authenticated-inline")
			awaitSIPTLSWriterIdle(t, server, accepted)
			reply := preparedEndpointTLS(t, server, "accepted-reply")
			replyWire := sendEndpointTLSInlineTest(t, accepted, reply)
			requireTCPFrame(t, endpointAwait(t, clientFrames), clientUp.transport, StreamOutbound, peer, replyWire, []byte{'s', 0, 'p', 0}, "accepted-reply")
			endpointQuiet(t, completions)

			if err := accepted.ForceShutdown(); err != nil {
				t.Fatal(err)
			}
			select {
			case disconnected := <-serverEvents:
				if disconnected.transport != serverUp.transport || disconnected.event != TransportStateDisconnected || disconnected.stream.State != StreamDisconnected {
					t.Fatalf("forced held TLS transport reported wrong state: %+v", disconnected)
				}
			default:
				t.Fatal("ForceShutdown returned before TLS disconnection was visible")
			}
			requireSIPTLSState(t, serverEvents, TransportStateShutdown, StreamInbound)
			if info, ok := accepted.TLSInfo(); !ok || info.AttemptID != serverUp.tls.AttemptID || !info.Established {
				t.Fatalf("forced TLS disconnect overwrote established handshake history: %+v, present %t", info, ok)
			}
			requireSIPTLSState(t, clientEvents, TransportStateDisconnected, StreamOutbound)
			requireSIPTLSState(t, clientEvents, TransportStateShutdown, StreamOutbound)
			endpointQuiet(t, serverEvents)
			dropAccepted()
			if destroyed := requireSIPTLSState(t, serverEvents, TransportStateDestroyed, StreamInbound); destroyed.transport != serverUp.transport {
				t.Fatalf("final held TLS destruction = %+v", destroyed)
			}
			endpointQuiet(t, serverEvents)
			endpointQuiet(t, completions)
		})
	}
}

func TestEndpointTLSAuthenticationFailureNeverTransmitsQueuedSIP(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP authentication test CA")
	otherCA := newSIPTLSAuthority(t, "unrelated SIP TLS root")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	for _, tc := range []struct {
		name, expected string
		roots          *x509.CertPool
		want           TLSVerificationStatus
	}{
		{"wrong trust root", sipTLSIdentity, otherCA.trust(), TLSVerificationTrust},
		{"mismatched reference", "wrong.sip.example.test", ca.trust(), TLSVerificationIdentity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			defer e.Close()
			states := make(chan sipTLSStateObservation, 8)
			options := sipTLSVersionOptions(tls.VersionTLS12)
			startEndpointTLSTest(t, e, tcpEndpointTestBind, TLSListenerOptions{
				Server: TLSServerOptions{TLSOptions: options, Certificate: certificate}, StateHandler: observeSIPTLSState(states),
			})
			rawListener := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
			peer := rawListener.Addr().(*net.TCPAddr).AddrPort()
			policy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: options, Roots: tc.roots, ExpectedIdentity: tc.expected})
			outbound, err := e.AcquireTLS(peer, TLSAcquireOptions{Policy: policy})
			if outbound == nil || err != nil {
				t.Fatalf("AcquireTLS for pending verification failure = %v, %v", outbound, err)
			}
			drop := sync.OnceFunc(outbound.Release)
			defer drop()
			raw := tcpEndpointRawAccept(t, rawListener)
			if err := raw.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
				t.Fatal(err)
			}
			hello := make(chan string, 1)
			allow := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(allow) })
			defer unblock()
			secure := tls.Server(raw, &tls.Config{
				MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{sipTLSCipher},
				GetCertificate: func(info *tls.ClientHelloInfo) (*tls.Certificate, error) {
					hello <- info.ServerName
					<-allow
					return &certificate, nil
				},
			})
			type peerResult struct {
				handshake error
				read      error
				count     int
			}
			remote := make(chan peerResult, 1)
			go func() {
				result := peerResult{handshake: secure.HandshakeContext(t.Context())}
				if result.handshake == nil {
					var one [1]byte
					result.count, result.read = secure.Read(one[:])
				}
				remote <- result
			}()
			if sni := endpointAwait(t, hello); sni != tc.expected {
				t.Fatalf("independent server received SNI %q; want %q", sni, tc.expected)
			}
			out := preparedEndpointTLS(t, e, "do-not-transmit-before-server-authentication")
			wire := encodePrepared(t, out.Message())
			completions := make(chan loopSendObservation, 3)
			result, pending, err := outbound.Send(t.Context(), out, netip.AddrPort{}, captureLoopCompletion(completions, out, 23))
			requireLoopPending(t, result, pending, err)
			endpointQuiet(t, states)
			endpointQuiet(t, completions)
			unblock()
			failed := requireSIPTLSState(t, states, TransportStateDisconnected, StreamOutbound)
			var verification *TLSVerificationError
			if failed.transport != outbound.state.borrowed || failed.stream.State != StreamDisconnected || failed.tls.Established ||
				failed.tls.Verification != tc.want || failed.tls.Peer != peer || failed.tls.AttemptID == 0 ||
				!errors.As(failed.stream.Err, &verification) || verification.Err == nil || verification.Status != tc.want {
				t.Fatalf("TLS failed authentication state = %+v, want flags %v", failed, tc.want)
			}
			shutdown := requireSIPTLSState(t, states, TransportStateShutdown, StreamOutbound)
			completed := endpointAwait(t, completions)
			requireTCPSendObservation(t, completed, out, failed.transport, peer, wire, 23, 0, verification)
			dropCompletion := sync.OnceFunc(completed.retained.Release)
			defer dropCompletion()
			if completed.at.Before(shutdown.at) || shutdown.at.Before(failed.at) {
				t.Fatalf("failed TLS completion violated state order: %v, %v, %v", failed.at, shutdown.at, completed.at)
			}
			peerGot := endpointAwait(t, remote)
			var netErr net.Error
			if peerGot.count != 0 || peerGot.handshake == nil && (peerGot.read == nil || errors.As(peerGot.read, &netErr) && netErr.Timeout()) {
				t.Fatalf("independent TLS peer received SIP or did not observe closure: %+v", peerGot)
			}
			endpointQuiet(t, states)
			dropCompletion()
			drop()
			requireSIPTLSState(t, states, TransportStateDestroyed, StreamOutbound)
			endpointQuiet(t, completions)
			endpointQuiet(t, states)
		})
	}
}

type sipTLSSigningGate struct {
	crypto.Signer
	entered chan<- struct{}
	allow   <-chan struct{}
}

func (s sipTLSSigningGate) Sign(random io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	s.entered <- struct{}{}
	<-s.allow
	return s.Signer.Sign(random, digest, opts)
}

func TestEndpointTLSRequiredClientCertificateFailedAcceptAndPendingSend(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP server authentication CA")
	clientCA := newSIPTLSAuthority(t, "SIP client authentication CA")
	credential := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	server := newEndpointTest(t, Config{})
	defer server.Close()
	client := newEndpointTest(t, Config{})
	defer client.Close()
	serverStates, clientStates := make(chan sipTLSStateObservation, 8), make(chan sipTLSStateObservation, 8)
	failedAccepts := make(chan TLSAcceptFailure, 3)
	serverFrames := make(chan tcpFrameObservation, 2)
	registerEndpointDispatchTest(t, server, Module{Name: "inspect-uncredentialed-TLS", ReceiveRequest: func(in *ReceiveContext) bool {
		serverFrames <- inspectTCPFrame(in)
		return true
	}})
	signer, ok := credential.PrivateKey.(crypto.Signer)
	if !ok {
		t.Fatal("server private key cannot sign the TLS transcript")
	}
	started := make(chan struct{}, 1)
	allow := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(allow) })
	defer unblock()
	gated := credential
	gated.PrivateKey = sipTLSSigningGate{signer, started, allow}
	common := sipTLSVersionOptions(tls.VersionTLS12)
	l := startEndpointTLSTest(t, server, tcpEndpointTestBind, TLSListenerOptions{
		Server:       TLSServerOptions{TLSOptions: common, Certificate: gated, ClientRoots: clientCA.trust(), RequireClientCertificate: true},
		StateHandler: observeSIPTLSState(serverStates), AcceptFailed: func(failure TLSAcceptFailure) { failedAccepts <- failure },
	})
	options := TLSServerOptions{TLSOptions: common, Certificate: credential}
	startEndpointTLSTest(t, client, tcpEndpointTestBind, TLSListenerOptions{Server: options, StateHandler: observeSIPTLSState(clientStates)})
	policy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: common})
	peer := l.LocalAddr()
	outbound, err := client.AcquireTLS(peer, TLSAcquireOptions{Policy: policy})
	if err != nil || outbound == nil {
		t.Fatalf("AcquireTLS for missing client credential = %v, %v", outbound, err)
	}
	drop := sync.OnceFunc(outbound.Release)
	defer drop()
	endpointAwait(t, started)
	out := preparedEndpointTLS(t, client, "cannot-send-without-client-certificate")
	wire := encodePrepared(t, out.Message())
	sends := make(chan loopSendObservation, 2)
	result, pending, err := outbound.Send(t.Context(), out, netip.AddrPort{}, captureLoopCompletion(sends, out, 48))
	requireLoopPending(t, result, pending, err)
	endpointQuiet(t, sends)
	endpointQuiet(t, clientStates)
	endpointQuiet(t, serverStates)
	endpointQuiet(t, serverFrames)
	unblock()
	accept := endpointAwait(t, failedAccepts)
	var trust *TLSVerificationError
	if accept.Info.AttemptID == 0 || accept.Info.Role != TLSRoleServer || accept.Info.Established || accept.Info.Local != peer || !accept.Info.Peer.IsValid() ||
		accept.Info.Peer.Addr() != tcpEndpointTestBind.Addr() || accept.Info.PeerCertificate != nil || !errors.As(accept.Err, &trust) || trust.Status != TLSVerificationTrust {
		t.Fatalf("missing-client-certificate failed accept = %+v, cause %v", accept.Info, accept.Err)
	}
	clientFailed := requireSIPTLSState(t, clientStates, TransportStateDisconnected, StreamOutbound)
	if clientFailed.stream.Err == nil || clientFailed.tls.Established || clientFailed.tls.Local != accept.Info.Peer || clientFailed.tls.Peer != accept.Info.Local ||
		clientFailed.transport != outbound.state.borrowed {
		t.Fatalf("missing client credential peer-local diagnosis = %+v; failed accept %+v", clientFailed, accept.Info)
	}
	requireSIPTLSState(t, clientStates, TransportStateShutdown, StreamOutbound)
	completed := endpointAwait(t, sends)
	requireTCPSendObservation(t, completed, out, clientFailed.transport, peer, wire, 48, 0, clientFailed.stream.Err)
	completed.retained.Release()
	drop()
	requireSIPTLSState(t, clientStates, TransportStateDestroyed, StreamOutbound)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	endpointQuiet(t, failedAccepts)
	endpointQuiet(t, serverStates)
	endpointQuiet(t, serverFrames)
	endpointQuiet(t, clientStates)
	endpointQuiet(t, sends)
}

func TestEndpointTLSReuseRequiresSameImmutableClientPolicy(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP TLS reuse CA")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity, sipTLSSecondIdentity)
	server := newEndpointTest(t, Config{})
	defer server.Close()
	client := newEndpointTest(t, Config{})
	defer client.Close()
	options := sipTLSVersionOptions(tls.VersionTLS12)
	serverOptions := TLSServerOptions{TLSOptions: options, Certificate: certificate}
	states := make(chan sipTLSStateObservation, 16)
	peerStates := make(chan sipTLSStateObservation, 16)
	l := startEndpointTLSTest(t, server, tcpEndpointTestBind, TLSListenerOptions{Server: serverOptions, StateHandler: observeSIPTLSState(peerStates)})
	policy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: options})
	copyOfPolicy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: options})
	secondName := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: options, ExpectedIdentity: sipTLSSecondIdentity})
	factory := startEndpointTLSTest(t, client, tcpEndpointTestBind, TLSListenerOptions{
		Server: serverOptions, DefaultClient: policy, StateHandler: observeSIPTLSState(states),
	})
	peer := l.LocalAddr()
	acquire := func(options TLSAcquireOptions) *Transport {
		t.Helper()
		tr, err := client.AcquireTLS(peer, options)
		if tr == nil || err != nil {
			t.Fatalf("AcquireTLS for reuse = %v, %v", tr, err)
		}
		t.Cleanup(tr.Release)
		return tr
	}
	first := acquire(TLSAcquireOptions{})
	firstUp := requireSIPTLSState(t, states, TransportStateConnected, StreamOutbound)
	if firstUp.transport.state != first.state {
		t.Fatalf("default policy connected wrong TLS transport: %+v", firstUp)
	}
	requireSIPTLSState(t, peerStates, TransportStateConnected, StreamInbound)
	ordinary := acquire(TLSAcquireOptions{Policy: policy})
	if ordinary == first || ordinary.state != first.state {
		t.Fatal("same immutable policy did not reuse TLS stream with separate reference")
	}
	separate := acquire(TLSAcquireOptions{Policy: copyOfPolicy})
	separateUp := requireSIPTLSState(t, states, TransportStateConnected, StreamOutbound)
	if separate.state == first.state || separateUp.transport.state != separate.state || separateUp.tls.ServerName != sipTLSIdentity {
		t.Fatalf("distinct policy object improperly reused same established TLS stream: %+v", separateUp)
	}
	requireSIPTLSState(t, peerStates, TransportStateConnected, StreamInbound)
	other := acquire(TLSAcquireOptions{Policy: secondName})
	otherUp := requireSIPTLSState(t, states, TransportStateConnected, StreamOutbound)
	serverUp := requireSIPTLSState(t, peerStates, TransportStateConnected, StreamInbound)
	if other.state == first.state || other.state == separate.state || otherUp.transport.state != other.state ||
		otherUp.tls.ServerName != sipTLSSecondIdentity || serverUp.tls.ServerName != sipTLSSecondIdentity {
		t.Fatalf("alternate SNI/reference was not negotiated independently: %+v, peer %+v", otherUp, serverUp)
	}
	selected := acquire(TLSAcquireOptions{Policy: policy, Selected: first, DisableReuse: true})
	if selected.state != first.state || selected == first {
		t.Fatal("eligible TLS selection lost precedence to disabled reuse")
	}
	if tr, err := client.AcquireTLS(peer, TLSAcquireOptions{Policy: secondName, Selected: first}); tr != nil || err == nil {
		t.Fatalf("mismatched explicit TLS policy fell back to another stream: %v, %v", tr, err)
	}
	newConnection := acquire(TLSAcquireOptions{Policy: policy, DisableReuse: true})
	newUp := requireSIPTLSState(t, states, TransportStateConnected, StreamOutbound)
	if newConnection.state == first.state || newUp.transport.state != newConnection.state {
		t.Fatalf("disable reuse did not initiate a distinct TLS stream: %+v", newUp)
	}
	requireSIPTLSState(t, peerStates, TransportStateConnected, StreamInbound)
	if err := factory.Close(); err != nil {
		t.Fatal(err)
	}
	if after := acquire(TLSAcquireOptions{Policy: policy}); after.state != first.state {
		t.Fatal("eligible TLS connection was not reusable after its factory closed")
	}
	endpointQuiet(t, states)
	endpointQuiet(t, peerStates)
}

func sipTLSTestWire(id string, body []byte) []byte {
	return bytes.Replace(tcpEndpointWire(id, body), []byte("SIP/2.0/TCP"), []byte("SIP/2.0/TLS"), 1)
}

func TestEndpointTLSFramingKeepsCompleteCountedFramesBeforePartialEOF(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP TLS framing CA")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	for _, tc := range []struct {
		name, network string
		bind          netip.AddrPort
		kind          TransportType
	}{
		{"IPv4", "tcp4", tcpEndpointTestBind, TransportTLS},
		{"IPv6", "tcp6", netip.MustParseAddrPort("[::1]:0"), TransportTLS6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := tcpEndpointRawListener(t, tc.network, tc.bind)
			_ = probe.Close()
			e := newEndpointTest(t, Config{Limits: EndpointLimits{FrameHolds: 2, FrameRetentionBytes: 4096}})
			defer e.Close()
			frames := make(chan tcpFrameObservation, 3)
			states := make(chan sipTLSStateObservation, 8)
			registerEndpointDispatchTest(t, e, Module{Name: "keep-SIP-TLS-frame", ReceiveRequest: func(in *ReceiveContext) bool {
				observed := inspectTCPFrame(in)
				observed.hold, observed.holdErr = in.HoldFrame()
				frames <- observed
				return true
			}})
			l := startEndpointTLSTest(t, e, tc.bind, TLSListenerOptions{
				Server:       TLSServerOptions{TLSOptions: sipTLSVersionOptions(tls.VersionTLS13), Certificate: certificate},
				StateHandler: observeSIPTLSState(states),
			})
			raw := tcpEndpointRawDial(t, tc.network, l.LocalAddr())
			secure := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, RootCAs: ca.trust(), ServerName: sipTLSIdentity})
			ctx, cancel := context.WithTimeout(t.Context(), endpointTestWait)
			defer cancel()
			if err := secure.HandshakeContext(ctx); err != nil {
				t.Fatal(err)
			}
			up := requireSIPTLSState(t, states, TransportStateConnected, StreamInbound)
			peer := raw.LocalAddr().(*net.TCPAddr).AddrPort()
			requireSIPTLSConnected(t, up, peer, tls.VersionTLS13, TLSRoleServer)
			if up.transport.Info() != tc.kind.Info() {
				t.Fatalf("accepted TLS metadata = %+v, want %+v", up.transport.Info(), tc.kind.Info())
			}
			if err := secure.SetWriteDeadline(time.Now().Add(endpointTestWait)); err != nil {
				t.Fatal(err)
			}
			firstBody, secondBody := []byte{0, 'a', 0}, []byte{'b', 0, 'c', 0}
			firstWire, secondWire := sipTLSTestWire("first-record", firstBody), sipTLSTestWire("second-record", secondBody)
			partial := sipTLSTestWire("must-not-dispatch", []byte("truncated TLS suffix"))
			prefix := append([]byte("\r\n\r\n"), firstWire[:len(firstWire)-1]...)
			if n, err := secure.Write(prefix); err != nil || n != len(prefix) {
				t.Fatalf("TLS write fragmented prefix = %d, %v", n, err)
			}
			endpointQuiet(t, frames)
			joined := append(bytes.Clone(firstWire[len(firstWire)-1:]), secondWire...)
			joined = append(joined, partial[:len(partial)-4]...)
			if n, err := secure.Write(joined); err != nil || n != len(joined) {
				t.Fatalf("TLS remainder, coalesced complete frame and partial suffix write = %d, %v", n, err)
			}
			first, second := endpointAwait(t, frames), endpointAwait(t, frames)
			for _, observed := range []tcpFrameObservation{first, second} {
				if observed.hold != nil {
					defer observed.hold.Release()
				}
			}
			requireTCPFrame(t, first, up.transport, StreamInbound, peer, firstWire, firstBody, "first-record")
			requireTCPFrame(t, second, up.transport, StreamInbound, peer, secondWire, secondBody, "second-record")
			if first.hold == nil || second.hold == nil || first.holdErr != nil || second.holdErr != nil || first.available > len(firstWire)+len(secondWire)+len(partial)-4 ||
				second.available > len(secondWire)+len(partial)-4 {
				t.Fatalf("coalesced TLS windows exceeded backing or exposed wrong extents: holds %v and %v, availability %d and %d", first.holdErr, second.holdErr, first.available, second.available)
			}
			if err := secure.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			closed := requireSIPTLSState(t, states, TransportStateDisconnected, StreamInbound)
			var framing *sip.FrameError
			if closed.transport != up.transport || !errors.As(closed.stream.Err, &framing) || framing.Kind != sip.FrameTruncated ||
				!closed.tls.Established || closed.tls.AttemptID != up.tls.AttemptID {
				t.Fatalf("partial TLS EOF did not preserve negotiated state or report truncated framing: %+v", closed)
			}
			requireSIPTLSState(t, states, TransportStateShutdown, StreamInbound)
			requireSIPTLSState(t, states, TransportStateDestroyed, StreamInbound)
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(first.hold.FrameBytes(), firstWire) || !bytes.Equal(second.hold.FrameBytes(), secondWire) {
				t.Fatal("retained frame bytes were changed by partial suffix or transport retirement")
			}
			endpointQuiet(t, frames)
			endpointQuiet(t, states)
		})
	}
}

type sipTLSTransportObserver struct {
	net.Conn
	sawEOF atomic.Bool
}

func (observer *sipTLSTransportObserver) Read(dst []byte) (int, error) {
	n, err := observer.Conn.Read(dst)
	if errors.Is(err, io.EOF) {
		observer.sawEOF.Store(true)
	}
	return n, err
}

func TestEndpointTLS13RepliesToAuthenticatedPeerCloseAlert(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP TLS orderly close CA")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	e := newEndpointTest(t, Config{})
	defer e.Close()
	states := make(chan sipTLSStateObservation, 8)
	l := startEndpointTLSTest(t, e, tcpEndpointTestBind, TLSListenerOptions{
		Server:       TLSServerOptions{TLSOptions: sipTLSVersionOptions(tls.VersionTLS13), Certificate: certificate},
		StateHandler: observeSIPTLSState(states),
	})
	raw := tcpEndpointRawDial(t, "tcp4", l.LocalAddr())
	if err := raw.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	observer := &sipTLSTransportObserver{Conn: raw}
	peer := tls.Client(observer, &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, RootCAs: ca.trust(), ServerName: sipTLSIdentity,
	})
	ctx, cancel := context.WithTimeout(t.Context(), endpointTestWait)
	defer cancel()
	if err := peer.HandshakeContext(ctx); err != nil {
		t.Fatal(err)
	}
	up := requireSIPTLSState(t, states, TransportStateConnected, StreamInbound)
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	var one [1]byte
	if n, err := peer.Read(one[:]); n != 0 || !errors.Is(err, io.EOF) || observer.sawEOF.Load() {
		t.Fatalf("peer did not get authenticated TLS1.3 close before transport EOF: %d bytes, error %v, TCP EOF %t", n, err, observer.sawEOF.Load())
	}
	for _, event := range []TransportStateEvent{TransportStateDisconnected, TransportStateShutdown, TransportStateDestroyed} {
		got := requireSIPTLSState(t, states, event, StreamInbound)
		if got.transport != up.transport || got.tls.AttemptID != up.tls.AttemptID {
			t.Fatalf("TLS orderly retirement identified the wrong stream: %+v", got)
		}
	}
	endpointQuiet(t, states)
}

func TestEndpointTLSForceDuringVerificationDiscardsQueuedSIP(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP TLS pending force CA")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	server := newEndpointTest(t, Config{})
	defer server.Close()
	client := newEndpointTest(t, Config{})
	defer client.Close()
	states := make(chan sipTLSStateObservation, 8)
	received := make(chan tcpFrameObservation, 2)
	registerEndpointDispatchTest(t, server, Module{Name: "ignore-forced-queued-SIP", ReceiveRequest: func(in *ReceiveContext) bool {
		received <- inspectTCPFrame(in)
		return true
	}})
	options := sipTLSVersionOptions(tls.VersionTLS12)
	serverOptions := TLSServerOptions{TLSOptions: options, Certificate: certificate}
	l := startEndpointTLSTest(t, server, tcpEndpointTestBind, TLSListenerOptions{Server: serverOptions})
	startEndpointTLSTest(t, client, tcpEndpointTestBind, TLSListenerOptions{Server: serverOptions, StateHandler: observeSIPTLSState(states)})
	entered := make(chan TLSInfo, 1)
	canceled := make(chan error, 1)
	allow := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(allow) })
	defer unblock()
	policy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: options, Verify: func(ctx context.Context, info TLSInfo) error {
		entered <- info
		<-ctx.Done()
		canceled <- context.Cause(ctx)
		<-allow
		return nil // Eventual verification success after retirement must not publish the stream.
	}})
	peer := l.LocalAddr()
	tr, err := client.AcquireTLS(peer, TLSAcquireOptions{Policy: policy})
	if tr == nil || err != nil {
		t.Fatalf("AcquireTLS for pending forced retirement = %v, %v", tr, err)
	}
	drop := sync.OnceFunc(tr.Release)
	defer drop()
	observed := endpointAwait(t, entered)
	out := preparedEndpointTLS(t, client, "must-not-send-after-force")
	wire := encodePrepared(t, out.Message())
	sends := make(chan loopSendObservation, 2)
	result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, captureLoopCompletion(sends, out, 39))
	requireLoopPending(t, result, pending, err)
	forced := make(chan error, 1)
	go func() { forced <- tr.ForceShutdown() }()
	terminal := requireSIPTLSState(t, states, TransportStateDisconnected, StreamOutbound)
	if terminal.tls.Established || terminal.stream.Err == nil || terminal.tls.AttemptID != observed.AttemptID || terminal.transport != tr.state.borrowed {
		t.Fatalf("force while verifying published incorrect TLS diagnostics: %+v", terminal)
	}
	requireSIPTLSState(t, states, TransportStateShutdown, StreamOutbound)
	completed := endpointAwait(t, sends)
	requireTCPSendObservation(t, completed, out, terminal.transport, peer, wire, 39, 0, terminal.stream.Err)
	completed.retained.Release()
	if err := endpointAwait(t, canceled); err == nil {
		t.Fatal("force retirement did not cancel application verification")
	}
	if err := endpointAwait(t, forced); err != nil {
		t.Fatal(err)
	}
	endpointQuiet(t, received)
	unblock()
	drop()
	requireSIPTLSState(t, states, TransportStateDestroyed, StreamOutbound)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	endpointQuiet(t, received)
	endpointQuiet(t, states)
	endpointQuiet(t, sends)
}

type sipTLSVetoProbe struct {
	isCalls     atomic.Int32
	unwrapCalls atomic.Int32
}

func (*sipTLSVetoProbe) Error() string { return "custom SIP TLS verifier veto" }

func (probe *sipTLSVetoProbe) Is(error) bool {
	probe.isCalls.Add(1)
	return false
}

func (probe *sipTLSVetoProbe) Unwrap() error {
	probe.unwrapCalls.Add(1)
	return nil
}

func TestEndpointTLSVerifierVetoPreservedWithoutTraversingCallerError(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP TLS verifier veto CA")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	server := newEndpointTest(t, Config{})
	defer server.Close()
	client := newEndpointTest(t, Config{})
	defer client.Close()
	states := make(chan sipTLSStateObservation, 8)
	frames := make(chan tcpFrameObservation, 2)
	registerEndpointDispatchTest(t, server, Module{Name: "verifier-veto-ingress", ReceiveRequest: func(in *ReceiveContext) bool {
		frames <- inspectTCPFrame(in)
		return true
	}})
	common := sipTLSVersionOptions(tls.VersionTLS12)
	serverOptions := TLSServerOptions{TLSOptions: common, Certificate: certificate}
	l := startEndpointTLSTest(t, server, tcpEndpointTestBind, TLSListenerOptions{Server: serverOptions})
	startEndpointTLSTest(t, client, tcpEndpointTestBind, TLSListenerOptions{Server: serverOptions, StateHandler: observeSIPTLSState(states)})
	allow := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(allow) })
	defer unblock()
	checked := make(chan TLSInfo, 1)
	veto := &sipTLSVetoProbe{}
	policy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: common, Verify: func(_ context.Context, info TLSInfo) error {
		checked <- info
		<-allow
		return veto
	}})
	peer := l.LocalAddr()
	tr, err := client.AcquireTLS(peer, TLSAcquireOptions{Policy: policy})
	if tr == nil || err != nil {
		t.Fatalf("AcquireTLS for custom verifier veto = %v, %v", tr, err)
	}
	drop := sync.OnceFunc(tr.Release)
	defer drop()
	observation := endpointAwait(t, checked)
	if observation.Verification != 0 || observation.Established {
		t.Fatalf("custom verifier did not run after clean mandatory checks before publication: %+v", observation)
	}
	out := preparedEndpointTLS(t, client, "queued-before-veto")
	wire := encodePrepared(t, out.Message())
	sends := make(chan loopSendObservation, 2)
	result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, captureLoopCompletion(sends, out, 44))
	requireLoopPending(t, result, pending, err)
	unblock()
	terminal := requireSIPTLSState(t, states, TransportStateDisconnected, StreamOutbound)
	requireSIPTLSState(t, states, TransportStateShutdown, StreamOutbound)
	completed := endpointAwait(t, sends)
	retry := preparedEndpointTLS(t, client, "send-after-verifier-veto")
	defer retry.Release()
	before := retry.Message()
	result, pending, err = tr.Send(t.Context(), retry, peer, nil)
	requireLoopRejected(t, retry, before, result, pending, err, ErrTransportUnavailable)
	if got := veto.isCalls.Load(); got != 0 || veto.unwrapCalls.Load() != 0 {
		t.Fatalf("TLS settlement invoked caller error methods: Is=%d, Unwrap=%d", got, veto.unwrapCalls.Load())
	}
	var terminalVerification, completionVerification *TLSVerificationError
	if terminal.tls.Established || terminal.tls.Verification != TLSVerificationApplication || terminal.tls.AttemptID != observation.AttemptID ||
		!errors.As(terminal.stream.Err, &terminalVerification) || terminalVerification.Status != TLSVerificationApplication || terminalVerification.Err != veto || //nolint:errorlint // Terminal diagnostics must retain the original veto.
		!errors.As(completed.result.Err, &completionVerification) || completionVerification.Status != TLSVerificationApplication || completionVerification.Err != veto { //nolint:errorlint // Completion must retain the original veto.
		t.Fatalf("TLS terminal or completion lost application veto diagnostics: %+v, %+v", terminal, completed)
	}
	requireTCPSendObservation(t, completed, out, terminal.transport, peer, wire, 44, 0, terminalVerification)
	completed.retained.Release()
	drop()
	requireSIPTLSState(t, states, TransportStateDestroyed, StreamOutbound)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	endpointQuiet(t, frames)
	endpointQuiet(t, states)
	endpointQuiet(t, sends)
}

func TestEndpointTLS13DrainsClaimedWriteBeforeReplyingToPeerCloseAlert(t *testing.T) {
	ca := newSIPTLSAuthority(t, "SIP TLS orderly write drain CA")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	e := newEndpointTest(t, Config{})
	defer e.Close()
	states := make(chan sipTLSStateObservation, 8)
	handles := make(chan *Transport, 1)
	observe := observeSIPTLSState(states)
	l := startEndpointTLSTest(t, e, tcpEndpointTestBind, TLSListenerOptions{
		Server:       TLSServerOptions{TLSOptions: sipTLSVersionOptions(tls.VersionTLS13), Certificate: certificate},
		WriteTimeout: 2 * endpointTestWait,
		StateHandler: func(tr *Transport, event TransportStateEvent) {
			if event == TransportStateConnected {
				handles <- tr.Retain()
			}
			observe(tr, event)
		},
	})
	raw := tcpEndpointRawDial(t, "tcp4", l.LocalAddr())
	if err := raw.SetReadBuffer(16 << 10); err != nil {
		t.Fatal(err)
	}
	if err := raw.SetReadDeadline(time.Now().Add(2 * endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	observer := &sipTLSTransportObserver{Conn: raw}
	peer := tls.Client(observer, &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, RootCAs: ca.trust(), ServerName: sipTLSIdentity,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*endpointTestWait)
	defer cancel()
	if err := peer.HandshakeContext(ctx); err != nil {
		t.Fatal(err)
	}
	up := requireSIPTLSState(t, states, TransportStateConnected, StreamInbound)
	tr := endpointAwait(t, handles)
	if tr == nil || tr == up.transport {
		t.Fatal("connected TLS handler did not retain an independently owned stream")
	}
	drop := sync.OnceFunc(tr.Release)
	defer drop()
	awaitSIPTLSWriterIdle(t, e, tr)
	out := preparedEndpointTLS(t, e, "drain-active-write-before-close-alert")
	body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, bytes.Repeat([]byte{0x2a}, 3<<20))
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Message().SetBody(body); err != nil {
		t.Fatal(err)
	}
	wire := encodePrepared(t, out.Message())
	type sendOutcome struct {
		result  TransportSendResult
		pending bool
		err     error
	}
	finished := make(chan sendOutcome, 1)
	completions := make(chan TransportSendResult, 2)
	writer := tr.Retain()
	if writer == nil {
		t.Fatal("could not acquire the writer's independent transport handle")
	}
	go func() {
		defer writer.Release()
		result, pending, err := writer.Send(ctx, out, netip.AddrPort{}, func(_ *SendContext, result TransportSendResult) { completions <- result })
		finished <- sendOutcome{result, pending, err}
	}()
	var one [1]byte
	if n, err := io.ReadFull(peer, one[:]); n != 1 || err != nil || one[0] != wire[0] {
		t.Fatalf("peer did not read an initial plaintext byte: count %d, byte %q, error %v", n, one[:], err)
	}
	endpointQuiet(t, finished)
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(endpointTestWait)
	defer deadline.Stop()
	for {
		e.mu.Lock()
		stream := tr.state.stream
		phase, orderly, writing, terminalReady := stream.Phase(), stream.OrderlyClosing(), stream.sends.Writing(), stream.TerminalReady()
		e.mu.Unlock()
		if phase == StreamDisconnected {
			if !orderly || !writing || terminalReady {
				t.Fatalf("peer TLS alert did not hold terminal publication for the active write: orderly %t, writing %t, terminal ready %t", orderly, writing, terminalReady)
			}
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("TLS alert did not claim peer stream termination during the active write")
		default:
			runtime.Gosched()
		}
	}
	endpointQuiet(t, states)
	endpointQuiet(t, finished)
	// The small window establishes backpressure until the terminal claim is
	// observed. Restore a larger window before measuring the orderly drain.
	if err := raw.SetReadBuffer(1 << 20); err != nil {
		t.Fatal(err)
	}
	rest := make([]byte, len(wire)-1)
	if n, err := io.ReadFull(peer, rest); n != len(rest) || err != nil || !bytes.Equal(rest, wire[1:]) {
		t.Fatalf("TLS write did not drain before replying to peer alert: %d bytes, want %d, error %v", n, len(rest), err)
	}
	result := endpointAwait(t, finished)
	requireLoopInline(t, result.result, result.pending, result.err, wire)
	if n, err := peer.Read(one[:]); n != 0 || !errors.Is(err, io.EOF) || observer.sawEOF.Load() {
		t.Fatalf("peer did not receive an authenticated TLS reply after draining: %d bytes, error %v, TCP EOF %t", n, err, observer.sawEOF.Load())
	}
	for _, event := range []TransportStateEvent{TransportStateDisconnected, TransportStateShutdown} {
		if got := requireSIPTLSState(t, states, event, StreamInbound); got.transport != up.transport {
			t.Fatalf("TLS write drain retired wrong transport in state %v", event)
		}
	}
	drop()
	requireSIPTLSState(t, states, TransportStateDestroyed, StreamInbound)
	endpointQuiet(t, states)
	endpointQuiet(t, completions)
}
