package endpoint

import (
	"errors"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/sip"
)

// Config configures a single endpoint. An empty Name uses the local hostname.
// HeaderParsers is copied at construction. Keep callback state valid during
// calls to the endpoint's parser and any parser snapshot retained by the caller.
// ParseDiagnostic, when set, follows sip.ParserOptions.Diagnostic.
type Config struct {
	Name                 string
	HeaderParsers        []sip.HeaderParserRegistration
	ParseDiagnostic      func(*sip.ParseError)
	Limits               EndpointLimits
	ReferenceDiagnostics *ReferenceDiagnosticsOptions
	// Logging enables endpoint-local structured diagnostics when a backend
	// is supplied. Its zero value is silent.
	Logging LoggingConfig
	// DNSResolver supplies configured DNS for named SIP destinations.
	// The caller owns the resolver and keeps it available until Close.
	DNSResolver *dns.Resolver
	// WebSocket configures automatic SIP WebSocket connections.
	WebSocket WebSocketClientOptions
	// EnableTransactions installs the transaction receive stage at priority
	// zero. Register early observers with a lower priority.
	EnableTransactions bool
	TransactionTimers  TransactionTimers
}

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
type EndpointLimits struct {
	Modules                int
	ExitCallbacks          int
	CapabilityItems        int
	PendingTimers          int
	TimerWorkers           int
	SocketRegistrations    int
	SocketOperations       int
	SocketBytes            int
	TransportRegistrations int
	TransportOperations    int
	TransportBytes         int
	FrameHolds             int
	FrameRetentionBytes    int
	StreamReadBytes        int
	TLSVerificationWorkers int
	LocationRequests       int
	LocationCandidates     int
	StatelessOperations    int
	Transactions           int
	TransactionBytes       int
	TransactionReplayBytes int
	Dialogs                int
	DialogBytes            int
}

func defaultEndpointLimits(limits EndpointLimits) EndpointLimits {
	limits.Modules = endpointDefaultLimit(limits.Modules, 32)
	limits.ExitCallbacks = endpointDefaultLimit(limits.ExitCallbacks, 32)
	limits.CapabilityItems = endpointDefaultLimit(limits.CapabilityItems, endpointCapabilityLimit)
	limits.PendingTimers = endpointDefaultLimit(limits.PendingTimers, 128)
	limits.TimerWorkers = endpointDefaultLimit(limits.TimerWorkers, min(4, limits.PendingTimers))
	limits.SocketRegistrations = endpointDefaultLimit(limits.SocketRegistrations, 64)
	limits.SocketOperations = endpointDefaultLimit(limits.SocketOperations, 128)
	limits.SocketBytes = endpointDefaultLimit(limits.SocketBytes, 8<<20)
	limits.TransportRegistrations = endpointDefaultLimit(limits.TransportRegistrations, 64)
	limits.TransportOperations = endpointDefaultLimit(limits.TransportOperations, 128)
	limits.TransportBytes = endpointDefaultLimit(limits.TransportBytes, 8<<20)
	limits.FrameHolds = endpointDefaultLimit(limits.FrameHolds, 128)
	limits.FrameRetentionBytes = endpointDefaultLimit(limits.FrameRetentionBytes, 8<<20)
	limits.StreamReadBytes = endpointDefaultLimit(limits.StreamReadBytes, 8<<20)
	limits.TLSVerificationWorkers = endpointDefaultLimit(limits.TLSVerificationWorkers, min(8, limits.SocketOperations))
	limits.LocationRequests = endpointDefaultLimit(limits.LocationRequests, 128)
	limits.LocationCandidates = endpointDefaultLimit(limits.LocationCandidates, 64)
	limits.StatelessOperations = endpointDefaultLimit(limits.StatelessOperations, 128)
	limits.Transactions = endpointDefaultLimit(limits.Transactions, 1024)
	limits.TransactionBytes = endpointDefaultLimit(limits.TransactionBytes, 2<<20)
	limits.TransactionReplayBytes = endpointDefaultLimit(limits.TransactionReplayBytes, 8<<20)
	limits.Dialogs = endpointDefaultLimit(limits.Dialogs, 1024)
	limits.DialogBytes = endpointDefaultLimit(limits.DialogBytes, 2<<20)
	return limits
}

func endpointDefaultLimit(value, fallback int) int {
	if value == 0 {
		return fallback
	}
	return value
}

func (limits EndpointLimits) validate() error {
	if limits.Modules < 0 || limits.ExitCallbacks < 0 || limits.CapabilityItems < 0 || limits.CapabilityItems > endpointCapabilityLimit {
		return endpointError("configure endpoint registration limits", "", errors.New("invalid module, exit or capability limit"))
	}
	if limits.PendingTimers > 0 && limits.TimerWorkers > limits.PendingTimers {
		return endpointError("configure endpoint timer limits", "", errors.New("timer worker limit exceeds pending timer limit"))
	}
	if limits.TransportRegistrations < 0 || limits.TransportOperations < 0 || limits.TransportBytes < 0 {
		return endpointError("configure endpoint transport limits", "", errors.New("negative transport limit"))
	}
	if limits.FrameHolds < 0 || limits.FrameRetentionBytes < 0 {
		return endpointError("configure endpoint frame retention limits", "", errors.New("negative frame retention limit"))
	}
	if limits.StreamReadBytes < 0 {
		return endpointError("configure endpoint stream limits", "", errors.New("negative stream read byte limit"))
	}
	if limits.TLSVerificationWorkers < 0 {
		return endpointError("configure endpoint TLS limits", "", errors.New("negative TLS verification worker limit"))
	}
	if limits.LocationRequests < 0 || limits.LocationCandidates < 0 {
		return endpointError("configure endpoint location limits", "", errors.New("negative location limit"))
	}
	if limits.StatelessOperations < 0 {
		return endpointError("configure endpoint stateless limit", "", errors.New("negative stateless operation limit"))
	}
	if limits.Transactions < 0 || limits.TransactionBytes < 0 || limits.TransactionReplayBytes < 0 {
		return endpointError("configure endpoint transaction limits", "", errors.New("negative transaction limit"))
	}
	if limits.Dialogs < 0 || limits.DialogBytes < 0 {
		return endpointError("configure endpoint dialog limits", "", errors.New("negative dialog limit"))
	}
	return nil
}
