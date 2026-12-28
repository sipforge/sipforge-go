package endpoint

import (
	"context"
	"errors"
	"io"
	"net"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/sip"
)

type locationCapacityError struct {
	cause error
}

func (e *locationCapacityError) Error() string { return e.cause.Error() }
func (e *locationCapacityError) Unwrap() error { return e.cause }

// Diagnostic classification uses known wrapper fields and sentinel identities.
// Application errors stay opaque, including their formatting and match hooks.
func diagnosticErrorCategory(err error) string {
	for range 8 {
		//nolint:errorlint // Diagnostic classification uses exact sentinel identity.
		switch err {
		case ErrEndpointCapacity, socket.ErrIOCapacity, dns.ErrResolverLimit:
			return "capacity"
		case context.Canceled:
			return "canceled"
		case context.DeadlineExceeded, ErrTransactionTimeout, dns.ErrQueryTimeout:
			return "timeout"
		case ErrTransportClosed, ErrEndpointClosed, dns.ErrResolverClosed, net.ErrClosed, io.EOF:
			return "closed"
		case ErrInvalidLocation:
			return "invalid_location"
		case dns.RCodeNameError:
			return "dns_name_error"
		case dns.ErrNoAnswer:
			return "no_address"
		case dns.ErrServiceUnavailable:
			return "service_unavailable"
		case dns.ErrNoService:
			return "no_service"
		case dns.ErrServiceReferral:
			return "dns_referral"
		case dns.ErrTruncatedResponse:
			return "dns_truncated"
		case ErrInvalidRoute, ErrUnsuitableTransport:
			return "invalid_route"
		case ErrInvalidTransaction, ErrTransactionState:
			return "invalid_transaction"
		case ErrInvalidDialog, ErrDialogState:
			return "invalid_dialog"
		case ErrInvalidReplacementRequest:
			return "invalid_replacement"
		case ErrUnsupportedRequestExtension:
			return "unsupported_extension"
		}
		switch cause := err.(type) { //nolint:errorlint // Inspect only known wrappers and keep application errors opaque.
		case *locationCapacityError:
			return "capacity"
		case *sip.FrameError, incompleteStreamFrameError:
			return "invalid_frame"
		case *sip.ParseError:
			return "invalid_message"
		case *socket.TLSVerificationError:
			return "tls_verification"
		case *EndpointError:
			if cause == nil || cause.Module != "" {
				return "local_failure"
			}
			err = cause.Err
		case *net.OpError:
			if cause == nil {
				return "local_failure"
			}
			err = cause.Err
		case *logging.OwnedError:
			if cause == nil {
				return "local_failure"
			}
			err = cause.Primary
		default:
			return "local_failure"
		}
	}
	return "local_failure"
}

// classifyDNSLocationError receives only an owned DNS result. Caller context
// causes and application provider errors do not flow through errors.Is here.
func classifyDNSLocationError(err error) error {
	if err != dns.ErrResolverLimit && errors.Is(err, dns.ErrResolverLimit) { //nolint:errorlint // Preserve the bare owned sentinel.
		return &locationCapacityError{cause: err}
	}
	return err
}

func (e *Endpoint) logDiagnosticError(ctx context.Context, level LogLevel, component, operation, message string, err error) {
	if e != nil && e.logger.Enabled(level) {
		e.logger.Log(ctx, level, component, operation, message, LogErrorCategory("error", diagnosticErrorCategory(err)))
	}
}

func (e *Endpoint) logUntracedDiagnosticError(level LogLevel, component, operation, message string, err error) {
	if e != nil && e.logger.Enabled(level) {
		e.logger.LogUntraced(level, component, operation, message, LogErrorCategory("error", diagnosticErrorCategory(err)))
	}
}

func (e *Endpoint) logTransportLifecycle(level LogLevel, kind TransportType, operation, message string) {
	if e.logger.Enabled(level) {
		e.logger.LogUntraced(level, "transport", operation, message, LogString("transport", kind.Info().Protocol))
	}
}

func (e *Endpoint) logTransportDiagnosticError(level LogLevel, kind TransportType, operation, message string, err error) {
	if e.logger.Enabled(level) {
		e.logger.LogUntraced(level, "transport", operation, message,
			LogString("transport", kind.Info().Protocol), LogErrorCategory("error", diagnosticErrorCategory(streamIOError(err))))
	}
}

func (e *Endpoint) logTransportAcquisitionError(kind TransportType, err error) {
	if e == nil || err == nil || !e.logger.Permits(LogWarn) {
		return
	}
	level := LogDebug
	category := diagnosticErrorCategory(err)
	if category == "capacity" {
		level = LogWarn
	}
	if e.logger.Enabled(level) {
		e.logger.LogUntraced(level, "transport", "acquire", "transport acquisition refused",
			LogString("transport", kind.Info().Protocol), LogErrorCategory("error", category))
	}
}
