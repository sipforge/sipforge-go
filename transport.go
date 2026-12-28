package sipforge

import (
	"github.com/sipforge/sipforge-go/endpoint"
	"github.com/sipforge/sipforge-go/transport"
)

// TransportSendResult describes the local outcome of a submitted message.
type TransportSendResult = transport.SendResult

// TLSOptions configures the version range and negotiation deadline.
type TLSOptions = transport.TLSOptions

// TLSClientOptions configures server authentication and local credentials.
type TLSClientOptions = transport.TLSClientOptions

// TLSServerOptions supplies the listener's TLS identity and client trust.
type TLSServerOptions = transport.TLSServerOptions

// TLSVerifyFunc reviews a detached local handshake snapshot.
type TLSVerifyFunc = transport.TLSVerifyFunc

// TLSClientPolicy holds one validated, immutable outgoing TLS configuration.
type TLSClientPolicy = transport.TLSClientPolicy

// TLSRole identifies the local end of a negotiation.
type TLSRole = transport.TLSRole

const TLSRoleClient = transport.TLSRoleClient

const TLSRoleServer = transport.TLSRoleServer

// TLSCertificateInfo is a bounded summary of certificate identifiers and dates.
type TLSCertificateInfo = transport.TLSCertificateInfo

// TLSVerificationStatus records independent local certificate or application failures.
type TLSVerificationStatus = transport.TLSVerificationStatus

const TLSVerificationTrust = transport.TLSVerificationTrust

const TLSVerificationIdentity = transport.TLSVerificationIdentity

const TLSVerificationApplication = transport.TLSVerificationApplication

// TLSVerificationError reports a typed local verification failure.
type TLSVerificationError = transport.TLSVerificationError

// TLSInfo is a detached snapshot of one local TLS attempt.
type TLSInfo = transport.TLSInfo

// ErrTransportClosed indicates that the handle no longer permits transport work.
var ErrTransportClosed = transport.ErrClosed

// Transport identifies an endpoint-owned transport. Do not copy it by value.
// Startup and message contexts provide borrowed handles. Retain acquires an
// independent handle. Serialize Release with other operations on that handle.
type Transport = endpoint.Transport

// TransportStateEvent identifies a lifecycle transition on a transport.
type TransportStateEvent = transport.StateEvent

const TransportStateShutdown = transport.StateShutdown

const TransportStateDestroyed = transport.StateDestroyed

const TransportStateConnected = transport.StateConnected

const TransportStateDisconnected = transport.StateDisconnected

// TCPListenerOptions configures a listener and its connections. Zero timeouts
// select 10s for connect and write, 30s for initial idle and incomplete frames,
// and 60s for subsequent idle. Missing publication fields use the bound values.
type TCPListenerOptions = endpoint.TCPListenerOptions

// TCPAcquireOptions selects a connection for an outgoing use.
type TCPAcquireOptions = endpoint.TCPAcquireOptions

// StreamDirection identifies how a connection was established.
type StreamDirection = transport.StreamDirection

const StreamInbound = transport.StreamInbound

const StreamOutbound = transport.StreamOutbound

// StreamState describes the lifetime of a stream.
type StreamState = transport.StreamState

const StreamConnecting = transport.StreamConnecting

const StreamConnected = transport.StreamConnected

const StreamDisconnected = transport.StreamDisconnected

// StreamInfo snapshots the selected peer, direction and terminal error.
type StreamInfo = transport.StreamInfo

// TCPListener owns one accept chain and outbound factory. Use it by pointer.
// Closing the listener leaves established connections independent.
type TCPListener = transport.TCPListener

// TLSListenerOptions configures a TLS listener and its connection factory.
// Server is required. DefaultClient supplies the outgoing policy for
// acquisitions that omit a policy. EstablishTimeout bounds outgoing connect
// and handshake together and defaults to 30 seconds. Per-policy handshake
// caps still apply. The other deadlines and publication defaults follow TCP.
type TLSListenerOptions = endpoint.TLSListenerOptions

// TLSAcquireOptions selects a locally initiating authenticated connection.
// An eligible Selected handle takes precedence over ordinary reuse. Policy,
// when supplied, must match the selected transport's immutable policy.
type TLSAcquireOptions = endpoint.TLSAcquireOptions

// TLSAcceptFailure describes one failed local accept or negotiation. Info is
// independent of listener and socket lifetime.
type TLSAcceptFailure = endpoint.TLSAcceptFailure

// TLSListener owns a serial authenticated accept loop and an outgoing factory.
type TLSListener = transport.TLSListener

// TransportType identifies a network family or a local SIP transport profile.
type TransportType = transport.Type

// TransportInfo is an independent transport metadata snapshot.
type TransportInfo = transport.Info

const TransportUnspecified = transport.Unspecified

const TransportUDP = transport.UDP

const TransportUDP6 = transport.UDP6

const TransportTCP = transport.TCP

const TransportTCP6 = transport.TCP6

const TransportTLS = transport.TLS

const TransportTLS6 = transport.TLS6

const TransportLoop = transport.Loop

const TransportLoopDatagram = transport.LoopDatagram

// TransportWS identifies WebSocket over IPv4.
const TransportWS = transport.WS

// TransportWS6 identifies WebSocket over IPv6.
const TransportWS6 = transport.WS6

// TransportWSS identifies WebSocket over TLS and IPv4.
const TransportWSS = transport.WSS

// TransportWSS6 identifies WebSocket over TLS and IPv6.
const TransportWSS6 = transport.WSS6

// AddressFamily identifies the IP address family of a network transport.
type AddressFamily = transport.AddressFamily

const AddressFamilyAny = transport.AddressFamilyAny

const AddressFamilyIPv4 = transport.AddressFamilyIPv4

const AddressFamilyIPv6 = transport.AddressFamilyIPv6

// PublishedAddress is the SIP transport host and numeric port advertised to peers.
type PublishedAddress = transport.PublishedAddress

// UDPOptions configures a UDP transport.
type UDPOptions = transport.UDPOptions

// ErrTransportUnavailable indicates that a transport cannot perform the
// requested operation in its current state.
var ErrTransportUnavailable = transport.ErrUnavailable

// UDPPauseMode controls ownership of the socket after pausing UDP.
type UDPPauseMode = transport.UDPPauseMode

// UDPPauseRetainSocket leaves the bound socket available to WithPausedUDP.
const UDPPauseRetainSocket = transport.UDPPauseRetainSocket

// UDPPauseCloseSocket closes the socket and clears the local address.
const UDPPauseCloseSocket = transport.UDPPauseCloseSocket

// UDPRestartOptions chooses the next socket and its SIP publication.
type UDPRestartOptions = transport.UDPRestartOptions

// NewTLSClientPolicy validates the client TLS configuration.
func NewTLSClientPolicy(options TLSClientOptions) (*TLSClientPolicy, error) {
	return endpoint.NewTLSClientPolicy(options)
}

// WSListenerOptions configures a dedicated SIP WebSocket listener.
type WSListenerOptions = endpoint.WSListenerOptions

// WSSListenerOptions configures a dedicated TLS SIP WebSocket listener.
type WSSListenerOptions = endpoint.WSSListenerOptions

// WebSocketAcquireOptions configures an explicit WebSocket upgrade.
type WebSocketAcquireOptions = endpoint.WebSocketAcquireOptions

// WebSocketClientOptions configures outgoing WebSocket connections.
type WebSocketClientOptions = endpoint.WebSocketClientOptions

// WebSocketListener owns a dedicated SIP WebSocket listener.
type WebSocketListener = transport.WebSocketListener
