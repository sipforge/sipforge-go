package sipforge

import "github.com/sipforge/sipforge-go/endpoint"

// ErrEndpointClosed indicates that the endpoint has stopped admission.
var ErrEndpointClosed = endpoint.ErrEndpointClosed

// ErrEndpointCapacity indicates that an endpoint registration limit is full.
var ErrEndpointCapacity = endpoint.ErrEndpointCapacity

// EndpointError identifies an endpoint operation and preserves its cause.
// Module is set for operations involving a named module.
type EndpointError = endpoint.EndpointError

// Config configures a single endpoint. An empty Name uses the local hostname.
// HeaderParsers is copied at construction. Keep callback state valid during
// calls to the endpoint's parser and any parser snapshot retained by the caller.
// ParseDiagnostic, when set, follows sip.ParserOptions.Diagnostic.
type Config = endpoint.Config

// EndpointLimits bounds endpoint services and registration. Zero selects the
// default for a field. Defaults allow 32 modules, 32 exit callbacks, 32 items
// per capability list, 128 pending timers, up to four timer workers, 64 socket
// registrations, 128 socket operations and 8 MiB of socket operation storage.
// Transport defaults allow 64 registrations, 128 operations and 8 MiB of
// encoded message workspace. Frame retention defaults to 128 holds and 8 MiB
// of backing storage. Stream readers have a separate 8 MiB backing budget.
// TLS verification defaults to the smaller of eight and the socket operation limit.
// Location defaults to 128 outstanding requests and 64 candidates per result.
// StatelessOperations defaults to 128 outstanding stateless operations.
// Transactions defaults to 1,024 entries, TransactionBytes to 2 MiB, and
// TransactionReplayBytes to 8 MiB of retained wire messages.
// Dialogs defaults to 1,024 records and DialogBytes to 2 MiB of retained data.
type EndpointLimits = endpoint.EndpointLimits

// Endpoint owns a SIP endpoint's services and local protocol configuration.
// Create endpoints with NewEndpoint and use them by pointer.
type Endpoint = endpoint.Endpoint

// ReceiveDispatchOptions selects a starting position in receive order. The
// zero value traverses from the beginning with no priority restriction.
type ReceiveDispatchOptions = endpoint.ReceiveDispatchOptions

// Module describes a named endpoint participant. Lower priorities run first
// in receive traversals. Equal priorities follow registration order.
// Transmit and encoded hooks run in reverse receive order. All hooks are
// optional and run outside endpoint locks. Message hooks can run concurrently
// for independent operations and must not wait on endpoint closure.
type Module = endpoint.Module

// ModuleID identifies one module registration on its endpoint. Zero is
// unassigned. A removed registration's identity is never reused.
type ModuleID = endpoint.ModuleID

// ReferenceDiagnosticsOptions enables bounded ownership diagnostics.
// A zero entry budget retains misuse detection and counts omitted records.
type ReferenceDiagnosticsOptions = endpoint.ReferenceDiagnosticsOptions

// ReferenceReport contains independently owned reference metadata.
// Omitted counts active records outside the configured reporting budget.
type ReferenceReport = endpoint.ReferenceReport

// ReferenceInfo describes one recorded acquisition without retaining its
// resource or message contents. Stack contains program counters.
type ReferenceInfo = endpoint.ReferenceInfo

// ErrInvalidRequestTarget classifies a missing, ambiguous or invalid Request-URI.
var ErrInvalidRequestTarget = endpoint.ErrInvalidRequestTarget

// ErrInvalidRequestHeader classifies a missing, ambiguous or invalid input header.
var ErrInvalidRequestHeader = endpoint.ErrInvalidRequestHeader

// RequestSpec supplies values for an unsent SIP request. Select either the
// typed representation or the text representation for each field. A nonnil
// text slice supplies that field, even when empty. Target, From and To are
// required. An omitted Call-ID is generated and an omitted Contact stays absent.
// Keep all input storage stable until NewRequest returns.
type RequestSpec = endpoint.RequestSpec

// MessageView exposes a received message for the lifetime of its borrow.
// Copying the interface does not extend that lifetime. Clone before editing.
type MessageView = endpoint.MessageView

// ReceiveContext associates a received message with its transport and frame
// metadata. Ingress provides a borrow valid through the callback. Use Clone
// for an owned copy. Use the context by pointer and serialize all operations on
// it, including holding its frame and reading or setting module data. Distinct
// retained FrameRef handles can be read and released independently.
type ReceiveContext = endpoint.ReceiveContext

// FrameRef owns one hold on the original immutable frame. It keeps the
// parsed message and backing storage live without holding the transport.
// Use it by pointer and synchronize handoff across goroutines. Release must
// not race reads through this handle or its borrowed views.
type FrameRef = endpoint.FrameRef

// SendContext holds one owned reference to a prepared SIP message. Create it
// through endpoint or transaction preparation. Do not copy it by value.
// Serialize operations on the same handle, including Release, and serialize
// message access across all handles to the same send. A prepared message is
// independent of endpoint lifetime. Acceptance transfers the submitted handle;
// retain a separate reference before submitting to keep access afterward.
// Submit a CANCEL prepared by Transaction.PrepareCancel through
// Transaction.StartCancel, including when using a retained reference.
// Submit a dialog success ACK through Dialog.SendSuccessACK.
// Submit a registration draft through registration.Client.Send.
type SendContext = endpoint.SendContext

// NewEndpoint creates a live endpoint with its own timers and I/O service.
// Initialization failure unwinds services acquired by this call.
func NewEndpoint(cfg Config) (*Endpoint, error) {
	return endpoint.NewEndpoint(cfg)
}
