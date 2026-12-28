package dns

import (
	"errors"

	"github.com/sipforge/sipforge-go/internal/logging"
)

const maxResolverServiceQueries = 64

func (r *Resolver) registerService(query *ServiceQuery) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrResolverClosed
	}
	if len(r.services) >= maxResolverServiceQueries {
		return ErrResolverLimit
	}
	if r.services == nil {
		r.services = make(map[*ServiceQuery]struct{})
	}
	r.services[query] = struct{}{}
	r.active.Add(1)
	return nil
}

func (r *Resolver) releaseService(query *ServiceQuery) {
	r.mu.Lock()
	delete(r.services, query)
	r.mu.Unlock()
	r.active.Done()
}

func (r *Resolver) logService(deferred *logging.Deferred, trace logging.TraceContext, result ServiceResult, operation string) {
	if !r.logger.Permits(logging.Warn) {
		return
	}
	level, category := logging.Debug, ""
	if errors.Is(result.Err, ErrResolverLimit) {
		level, category = logging.Warn, "capacity"
	}
	if !deferred.Enabled(r.logger, level) {
		return
	}
	if level == logging.Debug {
		switch {
		case errors.Is(result.Err, ErrServiceUnavailable):
			category = "unavailable"
		case errors.Is(result.Err, ErrNoService):
			category = "no_service"
		case errors.Is(result.Err, ErrInvalidServiceAnswer):
			category = "invalid_answer"
		case errors.Is(result.Err, ErrNoAnswer):
			category = "no_address"
		default:
			_, category = resolveDiagnostic(result.Err)
		}
	}
	targets := int64(len(result.Endpoints))
	deferred.LogCapturedLazy(r.logger, trace, level, "dns", operation, "DNS service resolution completed", func(fields []logging.Field) []logging.Field {
		return append(fields, logging.String("outcome", category), logging.Int64("targets", targets))
	})
}
