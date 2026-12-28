// Package transportpolicy connects transport TLS policy to the socket owner.
package transportpolicy

import (
	"context"
	"net/netip"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
)

// Options configures the version range and negotiation deadline. Zero
// bounds select TLS 1.2 through TLS 1.3. Zero timeout selects ten seconds.
// An empty cipher list delegates suite selection to Go. The cipher list
// selects supported TLS 1.2 suites.
type Options struct {
	MinVersion, MaxVersion uint16
	CipherSuites           []uint16
	HandshakeTimeout       time.Duration
}

// SocketOptions projects the transport's TLS configuration into the backend.
func SocketOptions(options Options) socket.TLSOptions {
	return socket.TLSOptions{
		MinVersion: options.MinVersion, MaxVersion: options.MaxVersion,
		CipherSuites: options.CipherSuites, HandshakeTimeout: options.HandshakeTimeout,
	}
}

// Client stores the immutable backend policy and its reuse identity.
type Client struct {
	policy *socket.TLSClientPolicy
}

// WrapClient associates a validated backend policy with its public handle.
func WrapClient(policy *socket.TLSClientPolicy) *Client {
	return &Client{policy: policy}
}

// Backend returns the backend policy, or nil for an uninitialized handle.
func Backend(client *Client) *socket.TLSClientPolicy {
	if client == nil {
		return nil
	}
	return client.policy
}

// VerifyFunc reviews an unestablished handshake snapshot.
type VerifyFunc func(context.Context, Snapshot) error

// SocketVerify adapts a public verifier to the existing backend callback.
func SocketVerify(verify VerifyFunc) socket.TLSVerifyFunc {
	if verify == nil {
		return nil
	}
	return func(ctx context.Context, info socket.TLSInfo) error {
		return verify(ctx, Project(info))
	}
}

// Snapshot is a detached snapshot of one local TLS attempt. AttemptID identifies
// the attempt within the endpoint. Version and CipherSuite report negotiated
// values when available. Established describes local publication. The
// connection owner reports its current lifetime state separately.
type Snapshot struct {
	AttemptID                         uint64
	Role                              socket.TLSRole
	Local, Peer                       netip.AddrPort
	MinVersion, MaxVersion            uint16
	CipherSuites                      []uint16
	HandshakeTimeout                  time.Duration
	Version, CipherSuite              uint16
	ServerName                        string
	LocalCertificate, PeerCertificate *socket.TLSCertificateInfo
	Verification                      socket.TLSVerificationStatus
	Established                       bool
}

// Project consumes the independent snapshot from the socket owner.
func Project(info socket.TLSInfo) Snapshot {
	return Snapshot{
		AttemptID: info.AttemptID, Role: info.Role, Local: info.Local, Peer: info.Peer,
		MinVersion: info.MinVersion, MaxVersion: info.MaxVersion,
		CipherSuites: info.CipherSuites, HandshakeTimeout: info.HandshakeTimeout,
		Version: info.Version, CipherSuite: info.CipherSuite, ServerName: info.ServerName,
		LocalCertificate: info.LocalCertificate, PeerCertificate: info.PeerCertificate,
		Verification: info.Verification, Established: info.Established,
	}
}
