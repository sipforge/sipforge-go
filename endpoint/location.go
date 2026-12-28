package endpoint

import (
	"context"

	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/routing"
)

var (
	// ErrInvalidLocation identifies invalid location input or unusable provider metadata.
	ErrInvalidLocation = routing.ErrInvalidLocation
	// ErrLocationBusy indicates that a location or its completion is still running.
	ErrLocationBusy = routing.ErrLocationBusy
)

// LocationCandidate describes one concrete SIP destination.
type LocationCandidate = routing.Candidate

// LocationProvider locates a SIP target. Call Endpoint.Close outside the
// provider and its completions.
type LocationProvider = routing.Provider

// SetLocationProvider installs a provider or restores built-in location with
// nil. Replacement requires an open endpoint with no pending location or
// active location completion. The provider remains caller-owned.
func (e *Endpoint) SetLocationProvider(provider LocationProvider) error {
	const op = "set SIP location provider"
	if e == nil || e.done == nil {
		return endpointError(op, "", ErrEndpointClosed)
	}
	return endpointError(op, "", e.location.SetProvider(provider))
}

// Locate admits one SIP location and completes it once with independently
// owned candidates and the terminal status. An admission error invokes no
// completion. Literals, successful platform lookups, fully cached configured
// results and inline provider results complete before Locate returns.
// Deferred results may complete concurrently. Call
// Endpoint.Close outside the provider and completion callbacks.
func (e *Endpoint) Locate(ctx context.Context, target RouteTarget, complete func([]LocationCandidate, error)) error {
	return e.locate(ctx, target, complete, false, nil, true, nil)
}

// LocateSequence admits one location with the same result and cancellation
// contract as Locate. Once its outcome is claimed, it frees its request slot
// before invoking complete. The callback can immediately submit another
// location even at a LocationRequests limit of one. Close waits for the
// callback to return, and provider replacement remains busy until then.
// Call Close outside the provider and completion callbacks.
func (e *Endpoint) LocateSequence(ctx context.Context, target RouteTarget, complete func([]LocationCandidate, error)) error {
	return e.locate(ctx, target, complete, true, nil, true, nil)
}

func (e *Endpoint) locate(ctx context.Context, target RouteTarget, complete func([]LocationCandidate, error), sequence bool, captured *LogTraceContext, logResult bool, diagnostics *logging.Deferred) error {
	const op = "locate SIP target"
	if ctx == nil || target.Host == "" || complete == nil {
		return endpointError(op, "", ErrInvalidLocation)
	}
	if e == nil || e.done == nil {
		return endpointError(op, "", ErrEndpointClosed)
	}
	err := e.location.Locate(ctx, target, complete, routing.LocateOptions{
		Sequence: sequence, Captured: captured, LogResult: logResult, Diagnostics: diagnostics,
	})
	return endpointError(op, "", err)
}
