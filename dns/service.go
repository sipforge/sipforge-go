package dns

import (
	"errors"
	"fmt"
	"net/netip"
)

var (
	// ErrNoService indicates that a DNS response contains no service data.
	ErrNoService = errors.New("DNS response has no service answer")
	// ErrServiceReferral indicates a referral without an SRV answer. It wraps ErrNoService.
	ErrServiceReferral = fmt.Errorf("DNS service referral: %w", ErrNoService)
	// ErrServiceUnavailable indicates an explicit sole root SRV target.
	ErrServiceUnavailable = errors.New("DNS service is explicitly unavailable")
	// ErrInvalidServiceAnswer indicates an incompatible SRV or target answer.
	ErrInvalidServiceAnswer = errors.New("invalid DNS service answer")
)

// ServiceFamily selects address families for advertised service targets.
type ServiceFamily uint8

const (
	ServiceIPv4      ServiceFamily = iota // IPv4 addresses.
	ServiceIPv6                           // IPv6 addresses.
	ServiceDualStack                      // IPv4 and IPv6 addresses.
)

// ServiceFallback selects addresses of the original base domain when its
// service records are unavailable.
type ServiceFallback uint8

const (
	ServiceFallbackDefault   ServiceFallback = iota // A lookup after an empty default SRV answer.
	ServiceFallbackNone                             // Preserve the initial service outcome.
	ServiceFallbackIPv4                             // Resolve the original domain's IPv4 addresses.
	ServiceFallbackIPv6                             // Resolve the original domain's IPv6 addresses.
	ServiceFallbackDualStack                        // Resolve both address families of the original domain.
)

// ServiceOptions selects independent address families for advertised targets
// and for optional fallback to the original domain.
type ServiceOptions struct {
	Family   ServiceFamily
	Fallback ServiceFallback
}

// ServiceEndpoint describes one usable advertised target or base-domain
// fallback result. Target uses decoded DNS presentation. Addresses are owned.
type ServiceEndpoint struct {
	Target    string
	Port      uint16
	Priority  uint16
	Weight    uint16
	Addresses []netip.Addr
}

// ServiceResult contains the aggregate endpoints and outcome. When all
// advertised targets fail, Endpoints is present and empty. When the request
// is canceled or the initial service query fails, Endpoints is nil.
type ServiceResult struct {
	Endpoints []ServiceEndpoint
	Err       error
}
