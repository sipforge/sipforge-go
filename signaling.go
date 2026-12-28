package sipforge

import (
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/endpoint"
	"github.com/sipforge/sipforge-go/forwarding"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/transaction"
)

type DigestAlgorithm = auth.DigestAlgorithm

type DigestAlgorithmInfo = auth.DigestAlgorithmInfo

type DigestPolicy = auth.DigestPolicy

type DigestCredential = auth.DigestCredential

type DigestRole = auth.DigestRole

type DigestVerification = auth.DigestVerification

type DigestChallengeOptions = auth.DigestChallengeOptions

const DigestMD5 = auth.DigestMD5

const DigestSHA256 = auth.DigestSHA256

const DigestSHA512256 = auth.DigestSHA512256

const DigestAKAv1MD5 = auth.DigestAKAv1MD5

const DigestAKAv2MD5 = auth.DigestAKAv2MD5

const DigestOrigin = auth.DigestOrigin

const DigestProxy = auth.DigestProxy

var ErrDigestMissingChallenge = auth.ErrDigestMissingChallenge

var ErrInvalidDigestChallenge = auth.ErrInvalidDigestChallenge

var ErrDigestUnsupportedAlgorithm = auth.ErrDigestUnsupportedAlgorithm

var ErrDigestUnsupportedQOP = auth.ErrDigestUnsupportedQOP

var ErrDigestUnavailableCredentials = auth.ErrDigestUnavailableCredentials

var ErrDigestRejectedCredentials = auth.ErrDigestRejectedCredentials

var ErrInvalidDigestCredential = auth.ErrInvalidDigestCredential

var ErrDigestUnsupportedScheme = auth.ErrDigestUnsupportedScheme

var ErrDigestNoAuthorization = auth.ErrDigestNoAuthorization

var ErrInvalidDigestAuthorization = auth.ErrInvalidDigestAuthorization

var ErrDigestProofMismatch = auth.ErrDigestProofMismatch

// DigestLookup carries the borrowed endpoint context and selected authorization
// during one credential lookup.
type DigestLookup = endpoint.DigestLookup

// DigestServerOptions configures an origin or proxy for one realm. A zero
// role selects the origin. Lookup runs synchronously during verification.
type DigestServerOptions = endpoint.DigestServerOptions

// DigestServer attaches challenges and verifies credentials on endpoint
// messages. Its configuration is immutable.
type DigestServer = endpoint.DigestServer

// ErrInviteCancelled identifies a local INVITE retirement after a sent
// CANCEL and no INVITE final within 64 times the INVITE transaction's T1.
var ErrInviteCancelled = endpoint.ErrInviteCancelled

// ErrInvalidDialog indicates an invalid or conflicting dialog identity.
var ErrInvalidDialog = dialog.ErrInvalid

// ErrDialogState indicates that a dialog cannot perform the operation in its current state.
var ErrDialogState = dialog.ErrState

// ErrInvalidDialogURI indicates a missing or invalid ordinary SIP or SIPS dialog URI.
var ErrInvalidDialogURI = dialog.ErrInvalidURI

// DialogKey identifies one branch using exact, case-sensitive strings.
type DialogKey = dialog.Key

// DialogState describes the establishment of a branch on its endpoint.
type DialogState = dialog.State

const DialogInitial = dialog.Initial

const DialogEarly = dialog.Early

const DialogConfirmed = dialog.Confirmed

const DialogTerminated = dialog.Terminated

// DialogInfo is an independently owned snapshot of one dialog branch.
type DialogInfo = dialog.Info

// Dialog is a handle to one branch. Do not copy it by value. Owned handles
// must be released. Serialize Release with other operations on that handle.
// A retained handle can read its snapshot after lookup retirement or endpoint
// shutdown.
type Dialog = endpoint.Dialog

// ClientDialogOptions supplies the parties and initial routing for a client
// dialog. For each field use its typed or text form. Local and Remote describe
// From and To. The dialog owns its initial destination and Contact, which
// default to the remote and local party URIs respectively.
type ClientDialogOptions = endpoint.ClientDialogOptions

// DialogRequestOptions optionally selects a CSeq for preparation. Stateful
// submission uses the dialog's current local CSeq.
type DialogRequestOptions = endpoint.DialogRequestOptions

// DialogSendOptions selects a concrete transport and peer for an ordinary
// dialog request. A nil Transport uses the dialog's bound UDP socket. A
// zero Peer uses the selected stream's connected peer.
type DialogSendOptions = endpoint.DialogSendOptions

// ServerDialogOptions configures the local Contact for an initial server
// dialog. Supply a typed Contact or its text. NewServerDialog can use the
// local To URI when Contact is omitted.
type ServerDialogOptions = endpoint.ServerDialogOptions

// InviteResponseTemplate owns the response headers from a dialog's inbound
// INVITE. It can prepare responses after receipt returns, as long as
// the originating dialog and transaction are live. It does not retain either
// protocol resource and is safe for concurrent preparation.
type InviteResponseTemplate = endpoint.InviteResponseTemplate

// CapabilitySupport describes a peer's advertised support for a complete value.
type CapabilitySupport = dialog.CapabilitySupport

const CapabilityUnknown = dialog.CapabilityUnknown

const CapabilitySupported = dialog.CapabilitySupported

const CapabilityUnsupported = dialog.CapabilityUnsupported

// DialogUsageOptions configures the endpoint callbacks for a dialog usage.
type DialogUsageOptions = endpoint.DialogUsageOptions

// DialogUsage owns one dialog registration. Do not copy it by value.
type DialogUsage = endpoint.DialogUsage

// ErrDigestContinuationUnavailable indicates that a continuation is absent,
// has not been accepted, or has already been consumed.
var ErrDigestContinuationUnavailable = endpoint.ErrDigestContinuationUnavailable

// DigestChallengeHandler observes a 401 or 407 during SendContext.HandleDigestChallenge. Return
// true to defer processing. The request and response are borrowed for the
// callback. Retain the request and clone the response for later use.
// Treat both messages as read-only within the callback.
type DigestChallengeHandler = endpoint.DigestChallengeHandler

// DigestContinuationOptions configures optional application challenge handling.
type DigestContinuationOptions = endpoint.DigestContinuationOptions

// DigestContinuation is a single-use decision for one deferred challenge.
// Call Resume or Abandon after an accepting HandleDigestChallenge returns, while
// the sending owner is live. Concurrent calls and copies share one admission.
// The zero value is unavailable.
type DigestContinuation = endpoint.DigestContinuation

// ErrForwardHopLimit indicates an incoming Max-Forwards value of zero.
// Applications can return 483 for a response-bearing request or handle
// an OPTIONS request locally.
var ErrForwardHopLimit = forwarding.ErrHopLimit

// ForwardRequestOptions selects the target, branch and optional stateful
// upstream association for one forwarding leg. A nil Target keeps the
// received Request-URI. Retargeting keeps a SIPS resource on SIPS. A SIP
// resource routed over TLS retains its SIP scheme. An empty Branch derives
// a stable branch on the endpoint. Use distinct explicit branches for
// distinct forwarding legs.
// Upstream binds the leg to a live server transaction for SendForwardResponse.
// Keep inputs stable for the duration of preparation.
type ForwardRequestOptions = endpoint.ForwardRequestOptions

// InviteClientOptions configures a directly sent client INVITE.
type InviteClientOptions = endpoint.InviteClientOptions

// InviteServerOptions configures an INVITE server transaction.
type InviteServerOptions = endpoint.InviteServerOptions

// TransactionClientOptions configures a directly sent non-INVITE request.
type TransactionClientOptions = endpoint.TransactionClientOptions

// ServerResponseOptions controls the completion of a non-INVITE response.
type ServerResponseOptions = endpoint.ServerResponseOptions

// PendingTransportReport follows the transport of one accepted stateful
// request. Supply a zero-value report when opting in. Its methods may be
// called concurrently. Do not copy a report after first use.
type PendingTransportReport = endpoint.PendingTransportReport

// RegistrationPort is the endpoint capability for registration scheduler entries,
// guarded send admission and retained transports.
type RegistrationPort = endpoint.RegistrationPort

// RegistrationGuards carries one registration owner's admission and message
// checks. The endpoint invokes them through its guarded stateful send path.
type RegistrationGuards = endpoint.RegistrationGuards

// RegistrationFlow identifies one endpoint transport and its UDP socket
// binding. It is comparable and does not hold a transport reference.
type RegistrationFlow = endpoint.RegistrationFlow

// RegistrationTransportInfo reports metadata captured with a registration pin.
type RegistrationTransportInfo = endpoint.RegistrationTransportInfo

// ReplacesVerification reports the result of evaluating an incoming Replaces
// field. A nonzero StatusCode is the suggested rejection. A zero status with
// a nil Dialog is an ordinary INVITE. A matched Dialog is an owned handle
// that keeps the record alive even if its protocol state subsequently changes.
// A result with a Dialog must be released or have its ownership transferred.
type ReplacesVerification = endpoint.ReplacesVerification

// ErrInvalidReplacementRequest identifies an invalid URI-derived replacement
// INVITE. The send operation's usual ownership rules apply.
var ErrInvalidReplacementRequest = endpoint.ErrInvalidReplacementRequest

// ErrUnsupportedRequestExtension identifies a required option tag missing
// from the local endpoint's Supported capability.
var ErrUnsupportedRequestExtension = endpoint.ErrUnsupportedRequestExtension

// ErrInvalidRoute identifies an invalid request or unusable first Route.
var ErrInvalidRoute = routing.ErrInvalidRoute

// ErrMissingRouteSet indicates a non-SIP request target without a Route.
var ErrMissingRouteSet = routing.ErrMissingRouteSet

// ErrUnsuitableTransport indicates that a selected transport cannot serve the next hop.
var ErrUnsuitableTransport = routing.ErrUnsuitableTransport

// ErrRouteChanged indicates that routing edits invalidated a saved strict rewrite.
var ErrRouteChanged = routing.ErrRouteChanged

// RouteTarget holds an independently owned destination before resolution.
type RouteTarget = routing.Target

// RequestRouteOptions controls request route selection and preparation.
type RequestRouteOptions = endpoint.RequestRouteOptions

// ResponseRoute contains an independent host target and an optional observed
// peer for immediate submission on the receiving transport. The target's
// reference host preserves the Via sent-by host.
type ResponseRoute = routing.ResponseRoute

// ErrInvalidLocation identifies invalid location input or unusable provider metadata.
var ErrInvalidLocation = routing.ErrInvalidLocation

// ErrLocationBusy indicates that a location or its completion is still running.
var ErrLocationBusy = routing.ErrLocationBusy

// LocationCandidate describes one concrete SIP destination.
type LocationCandidate = routing.Candidate

// LocationProvider locates a SIP target. Call Endpoint.Close outside the
// provider and its completions.
type LocationProvider = routing.Provider

// StatefulRequestOptions configures an ordinary stateful request.
type StatefulRequestOptions = endpoint.StatefulRequestOptions

// ViaSentByOverride selects a published Via address for one network transport.
type ViaSentByOverride = endpoint.ViaSentByOverride

// StatefulResponseOptions controls callbacks for a composite server response.
type StatefulResponseOptions = endpoint.StatefulResponseOptions

// ErrStatelessDatagramSize indicates that the request exceeds the UDP size
// limit or a one-shot body cannot be bounded within it before encoding.
var ErrStatelessDatagramSize = signaling.ErrDatagramSize

// StatelessOptions configures a structured stateless submission.
type StatelessOptions = endpoint.StatelessOptions

// StatelessResult describes one local delivery attempt. Candidate is empty
// when no socket candidate was reached. CanContinue applies to a failed
// request attempt that can advance to an alternate candidate.
type StatelessResult = endpoint.StatelessResult

// StatelessCompletion borrows the submitted message for one delivery result.
// Return true to continue a request when CanContinue is set. Call Endpoint.Close
// outside the callback. Independent submissions may complete concurrently.
type StatelessCompletion = endpoint.StatelessCompletion

// RawSendOptions selects a transport or transport type and an optional TLS
// client policy. An explicit peer defaults to UDP in the peer's family when
// both transport selections are zero. Keep a supplied handle live through
// admission.
type RawSendOptions = endpoint.RawSendOptions

// ResponseSendOptions selects a stateless response route. A supplied Route
// must match a snapshot from the original live receive context.
type ResponseSendOptions = endpoint.ResponseSendOptions

// ErrTransactionsDisabled indicates that the transaction service was
// omitted from the endpoint configuration.
var ErrTransactionsDisabled = endpoint.ErrTransactionsDisabled

// ErrInvalidTransaction identifies invalid message identity or a handle
// from an unrelated endpoint.
var ErrInvalidTransaction = transaction.ErrInvalid

// ErrTransactionExists indicates an already registered wire identity.
var ErrTransactionExists = endpoint.ErrTransactionExists

// ErrTransactionState indicates that a transaction cannot accept the operation.
var ErrTransactionState = endpoint.ErrTransactionState

// TransactionRole identifies the direction of a transaction.
type TransactionRole = transaction.Role

const TransactionClient = transaction.ClientRole

const TransactionServer = transaction.ServerRole

// TransactionState describes the observable phase of a registered or retained
// transaction.
type TransactionState = transaction.State

const TransactionNull = transaction.Null

const TransactionTrying = transaction.Trying

const TransactionTerminated = transaction.Terminated

const TransactionDestroyed = transaction.Destroyed

const TransactionCalling = transaction.Calling

const TransactionProceeding = transaction.Proceeding

const TransactionCompleted = transaction.Completed

const TransactionAccepted = transaction.Accepted

const TransactionConfirmed = transaction.Confirmed

// TransactionEventKind identifies what triggered an owner notification.
type TransactionEventKind = transaction.EventKind

const TransactionReceive = transaction.Receive

const TransactionLocalTermination = transaction.LocalTermination

const TransactionTimerTermination = transaction.TimerTermination

const TransactionEndpointShutdown = transaction.EndpointShutdown

const TransactionTransmit = transaction.Transmit

const TransactionProtocolTimer = transaction.ProtocolTimer

const TransactionTransportFailure = transaction.TransportFailure

// TransactionEvent reports a transition or matched receive. Receive borrows
// the associated input only during the owner callback. StatusCode carries the
// sent or received response status, or a local termination status. Err
// identifies a local transport failure, timeout or capacity outcome. For
// failed server responses, AttemptedStatusCode identifies the response that
// failed while StatusCode retains the transaction's previous status.
// TransmittedAt records the successful write time of a server response.
// It is zero when an INVITE response's transmit event publishes stream
// admission before the pending write has completed.
type TransactionEvent = endpoint.TransactionEvent

// TransactionHandler receives ordered events for one transaction. Events from
// independent transactions may overlap. The transaction argument is borrowed.
// Inspect or retain it during the callback. Call endpoint Close and synchronous
// state transitions of this transaction outside the callback. To redispatch
// a cloned matching receive synchronously, resume after the transaction stage.
type TransactionHandler = endpoint.TransactionHandler

// TransactionInfo is a value snapshot of transaction identity and state.
// Method is an immutable SIP method. Key can be used after the handle is gone.
type TransactionInfo = transaction.Info

// Transaction is an endpoint transaction handle. Do not copy it by value.
// Independently retained handles may be inspected concurrently. Serialize
// Release with other operations on the same handle.
type Transaction = endpoint.Transaction

// TransactionKey is an owned, comparable identity for transaction lookup.
type TransactionKey = transaction.Key

// ErrTransactionTimeout identifies a locally expired SIP transaction.
var ErrTransactionTimeout = endpoint.ErrTransactionTimeout

// TransactionTimers configures transaction protocol timers. Zero fields use
// the endpoint defaults at creation and preserve existing values on update.
type TransactionTimers = transaction.Timers

// InviteReplay owns a frozen INVITE response or success ACK and its original
// transport and peer. Methods may be called concurrently. The owner must
// call Release when the replay is no longer needed. Do not copy the handle.
type InviteReplay = endpoint.InviteReplay

// NewDigestServer validates and snapshots a Digest server configuration.
func NewDigestServer(options DigestServerOptions) (*DigestServer, error) {
	return endpoint.NewDigestServer(options)
}
