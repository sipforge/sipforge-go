package dns

import (
	"context"
	"errors"

	"github.com/sipforge/sipforge-go/internal/logging"
)

func (r *Resolver) captureTrace(ctx context.Context, deferred *logging.Deferred) logging.TraceContext {
	if !r.logger.Permits(logging.Error) {
		return logging.TraceContext{}
	}
	if deferred != nil {
		return logging.CapturedTrace(ctx)
	}
	return r.logger.Capture(ctx)
}

func (r *Resolver) logCapacity(deferred *logging.Deferred, trace logging.TraceContext, operation string) {
	if deferred.Enabled(r.logger, logging.Warn) {
		deferred.LogCapturedLazy(r.logger, trace, logging.Warn, "dns", operation, "DNS resolver capacity exceeded", func(fields []logging.Field) []logging.Field {
			return append(fields, logging.ErrorCategory("error", "capacity"))
		})
	}
}

func (r *Resolver) logCacheCapacity(trace logging.TraceContext) {
	if r.logger.Enabled(logging.Warn) {
		r.logger.LogCaptured(trace, logging.Warn, "dns", "cache_store", "DNS cache capacity exceeded",
			logging.ErrorCategory("error", "capacity"))
	}
}

func (r *Resolver) logResult(deferred *logging.Deferred, trace logging.TraceContext, err error, operation string) {
	if !r.logger.Permits(logging.Error) || (err == nil && !r.logger.Permits(logging.Debug)) {
		return
	}
	level, category := resolveDiagnostic(err)
	if !deferred.Enabled(r.logger, level) {
		return
	}
	deferred.LogCapturedLazy(r.logger, trace, level, "dns", operation, "DNS subscription completed", func(fields []logging.Field) []logging.Field {
		return append(fields, logging.String("outcome", category))
	})
}

func resolveDiagnostic(err error) (logging.Level, string) {
	var code ResponseCode
	switch {
	case err == nil:
		return logging.Debug, "answered"
	case errors.Is(err, RCodeNameError):
		return logging.Debug, "name_error"
	case errors.Is(err, ErrTruncatedResponse):
		return logging.Debug, "truncated"
	case errors.Is(err, ErrQueryTimeout):
		return logging.Debug, "timeout"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return logging.Debug, "canceled"
	case errors.As(err, &code):
		return logging.Debug, "response_code"
	case errors.Is(err, ErrQueryNetwork):
		return logging.Debug, "network"
	default:
		return logging.Error, "local_failure"
	}
}

func (r *Resolver) logNetworkFailure(trace logging.TraceContext) {
	if r.logger.Enabled(logging.Error) {
		r.logger.LogCaptured(trace, logging.Error, "dns", "exchange", "DNS exchange failed",
			logging.ErrorCategory("error", "network"))
	}
}

func (r *Resolver) logExchange(trace logging.TraceContext, retries uint64, rejected bool) {
	if retries == 0 && !rejected || !r.logger.Enabled(logging.Debug) {
		return
	}
	if retries != 0 {
		r.logger.LogCaptured(trace, logging.Debug, "dns", "retry", "DNS queries retransmitted",
			logging.Uint64("transmissions", retries))
	}
	if rejected {
		r.logger.LogCaptured(trace, logging.Debug, "dns", "reply_rejected", "DNS replies discarded")
	}
}
