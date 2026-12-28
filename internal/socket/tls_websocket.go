package socket

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
)

// ReserveWebSocketAuthorization shares the endpoint's bounded application
// verification workers across TLS, WebSocket listeners and late callbacks.
// A successful reservation must be held until the callback has returned.
func (h *TLSHandshakes) ReserveWebSocketAuthorization() (release func(), ok bool) {
	select {
	case h.verification <- struct{}{}:
		return func() { <-h.verification }, true
	default:
		return nil, false
	}
}

// ValidateWebSocketAuthority checks that the HTTPS identity and any explicit
// SNI in this policy are compatible with the original WebSocket host.
func (p *TLSClientPolicy) ValidateWebSocketAuthority(authority string) error {
	if p.valid() && p.MatchesReference(authority) && (p.serverName == "" || p.identity.permitsNativeVerification(p.serverName)) {
		return nil
	}
	return &TLSVerificationError{Status: TLSVerificationIdentity, Err: errors.New("TLS policy does not match the WebSocket authority")}
}

// NegotiateWebSocketClient authenticates a connected TCP socket before HTTP
// Upgrade. It consumes raw, closing it on failure or transferring it in the
// returned TLS connection on success. The verifier uses the manager's quota.
func (h *TLSHandshakes) NegotiateWebSocketClient(ctx context.Context, raw *net.TCPConn, policy *TLSClientPolicy, authority string) (*tls.Conn, TLSInfo, error) {
	if h == nil || !policy.valid() {
		_ = raw.Close()
		return nil, TLSInfo{}, errors.New("WebSocket TLS negotiation requires a client policy")
	}
	if err := policy.ValidateWebSocketAuthority(authority); err != nil {
		_ = raw.Close()
		return nil, TLSInfo{}, err
	}
	id, _ := parseTLSIdentity(authority)
	// Use the URI's DNS authority for both HTTPS identity and SNI. An IP
	// authority has no SNI name. Copying here does not mutate the caller's
	// policy or affect its use by ordinary SIP over TLS.
	bound := *policy
	bound.serverName = id.dns
	plan := tlsHandshakePlan{
		info:                   bound.newInfo(raw.LocalAddr().(*net.TCPAddr).AddrPort(), raw.RemoteAddr().(*net.TCPAddr).AddrPort()),
		options:                bound.tlsPolicyOptions,
		config:                 bound.config,
		verifyIdentity:         bound.verifyIdentity,
		verify:                 bound.verify,
		verifyBeforeCredential: bound.hasClientCertificate(),
	}
	return h.negotiateWebSocket(ctx, raw, plan)
}

// NegotiateWebSocketServer authenticates a connected TCP socket before HTTP
// Upgrade. It follows the same ownership contract as NegotiateWebSocketClient.
func (h *TLSHandshakes) NegotiateWebSocketServer(ctx context.Context, raw *net.TCPConn, policy *TLSServerPolicy) (*tls.Conn, TLSInfo, error) {
	if h == nil || !policy.valid() || policy.certificate == nil {
		_ = raw.Close()
		return nil, TLSInfo{}, errors.New("WebSocket TLS negotiation requires a server identity")
	}
	plan := tlsHandshakePlan{
		info:    policy.newInfo(raw.LocalAddr().(*net.TCPAddr).AddrPort(), raw.RemoteAddr().(*net.TCPAddr).AddrPort()),
		options: policy.tlsPolicyOptions,
		config:  policy.config,
		verify:  policy.verify,
	}
	return h.negotiateWebSocket(ctx, raw, plan)
}

func (h *TLSHandshakes) negotiateWebSocket(ctx context.Context, raw *net.TCPConn, plan tlsHandshakePlan) (*tls.Conn, TLSInfo, error) {
	info := plan.info
	info.AttemptID = h.nextAttempt.Add(1)
	conn, err := h.negotiate(ctx, raw, new(TLSAttempt), plan, &info)
	info.Established = err == nil
	return conn, info.clone(), err
}
