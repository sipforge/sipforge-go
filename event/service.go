// Package event implements SIP event packages and subscription usages.
package event

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

var (
	// ErrInvalidPackage identifies an invalid event package registration.
	ErrInvalidPackage = errors.New("invalid SIP event package")
	// ErrDuplicatePackage identifies a package already registered under the
	// same ASCII case-folded name.
	ErrDuplicatePackage = errors.New("SIP event package is already registered")
	// ErrUnsupportedPackage identifies an unavailable event package.
	ErrUnsupportedPackage = errors.New("unsupported SIP event package")
)

// Bound registrations and per-package media lists to the default
// endpoint capability capacity.
const packageLimit = 32

// Package describes an event package's token, default interval in seconds
// and notification Accept media ranges. Notifier enables incoming initial
// SUBSCRIBE recognition and advertisement in Allow-Events.
type Package struct {
	Name           string
	DefaultExpires uint32
	MediaTypes     []string
	Notifier       bool
	// AllowForks admits distinct initial NOTIFY branches during Timer N.
	AllowForks bool
	// UnsolicitedNotify leaves valid out-of-dialog NOTIFY requests without
	// an associated usage or transaction available to downstream modules.
	UnsolicitedNotify bool
	// ImplicitOnly allows SUBSCRIBE only as refresh or removal of a usage
	// created by the package's separate initial request.
	ImplicitOnly bool
}

// ServiceOptions configures the endpoint subscription service.
type ServiceOptions struct {
	// OnSubscribe may claim a SUBSCRIBE that starts a new usage. Its receive
	// context is borrowed through the call. Keep the callback prompt and
	// safe for concurrent calls. Returning false allows ordinary admission.
	// A supported initial request can continue to downstream modules.
	OnSubscribe func(*Service, *sipforge.ReceiveContext) bool
	// RefuseLegacySharing rejects new usages on existing dialogs with 403.
	// Matching refreshes and unsubscriptions still reach their notifier.
	RefuseLegacySharing bool
}

// Service owns the ordered event package registry for one endpoint.
// Its methods are safe for concurrent use. The endpoint stops it.
type Service struct {
	endpoint *sipforge.Endpoint
	options  ServiceOptions

	mu          sync.RWMutex
	packages    []Package
	closed      bool
	subscribers map[subscriberScope][]subscriptionMembership
	identities  map[notifyIdentity]*Subscriber
	notifiers   map[notifyIdentity]*Notifier
}

// NewService registers one subscription service on endpoint. Call it
// outside endpoint callbacks. The endpoint owns its registration lifetime.
// With transactions enabled, the service sends native initial request
// refusals. Without them, the request can continue through endpoint modules.
func NewService(endpoint *sipforge.Endpoint, options ServiceOptions) (*Service, error) {
	if endpoint == nil {
		return nil, sipforge.ErrEndpointClosed
	}
	s := &Service{endpoint: endpoint, options: options}
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name:           "sipforge.event.subscriptions",
		ReceiveRequest: s.receiveEventRequest,
		Stop: func(*sipforge.Endpoint) error {
			s.stopSubscribers()
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Endpoint returns this service's endpoint.
func (s *Service) Endpoint() *sipforge.Endpoint {
	if s == nil {
		return nil
	}
	return s.endpoint
}

// RegisterPackage registers one event and publishes its media types in the
// endpoint Accept capability. The registry owns the supplied values and
// holds up to 32 packages. A rejected registration leaves existing packages
// and advertisements in place.
func (s *Service) RegisterPackage(pkg Package) error {
	return s.registerPackage(pkg, nil, sip.Method{})
}

// RegisterExtensionPackage registers one event and atomically advertises
// its media, initial method and option tag. Host capability limits and
// duplicate registration leave the endpoint announcements unchanged.
func (s *Service) RegisterExtensionPackage(pkg Package, option []byte, method sip.Method) error {
	if len(option) == 0 || method.Kind() == sip.MethodInvalid {
		return ErrInvalidPackage
	}
	return s.registerPackage(pkg, option, method)
}

func (s *Service) registerPackage(pkg Package, option []byte, method sip.Method) error {
	if s == nil || s.endpoint == nil {
		return sipforge.ErrEndpointClosed
	}
	if len(pkg.MediaTypes) > packageLimit {
		return sipforge.ErrEndpointCapacity
	}
	if _, err := sip.NewEventHeader(sip.EventValue{Name: []byte(pkg.Name)}); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidPackage, err)
	}
	media, err := packageMediaTypes(pkg.MediaTypes)
	if err != nil {
		return err
	}
	pkg.MediaTypes = slices.Clone(pkg.MediaTypes)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return sipforge.ErrEndpointClosed
	}
	if _, exists := s.packageLocked(pkg.Name); exists {
		return ErrDuplicatePackage
	}
	if len(s.packages) == packageLimit {
		return sipforge.ErrEndpointCapacity
	}
	if option != nil {
		if err := s.endpoint.AddExtensionOffer(option, method, media...); err != nil {
			return err
		}
		s.packages = append(s.packages, pkg)
		return nil
	}
	// Preserve distinct case-sensitive parameter values. The shared SIP
	// parser has already isolated each item and trimmed surrounding space.
	header, _ := s.endpoint.Capability(sip.HeaderAccept)
	current, _ := header.ListValues()
	media = slices.DeleteFunc(media, func(value []byte) bool {
		return slices.ContainsFunc(current, func(item []byte) bool { return bytes.Equal(item, value) })
	})
	if err := s.endpoint.AddCapabilities(sip.HeaderAccept, media...); err != nil {
		return err
	}
	s.packages = append(s.packages, pkg)
	return nil
}

func packageMediaTypes(media []string) ([][]byte, error) {
	var values [][]byte
	for _, item := range media {
		src := []byte(item)
		if strings.ContainsAny(item, "\r\n") {
			return nil, fmt.Errorf("%w: invalid notification media type", ErrInvalidPackage)
		}
		header, consumed, err := sip.ParseHeaderValue([]byte("Accept"), src)
		fields, _ := header.ListValues()
		if err != nil || consumed != len(src) || len(fields) != 1 {
			return nil, fmt.Errorf("%w: expected one notification media type", ErrInvalidPackage)
		}
		// The wire codec checks additional sender constraints, including
		// duplicate parameters. Validate without allocating output storage.
		if _, err := header.WriteToBuffer(nil); err != nil && !errors.Is(err, io.ErrShortBuffer) {
			return nil, fmt.Errorf("%w: invalid notification Accept media range: %w", ErrInvalidPackage, err)
		}
		if !slices.ContainsFunc(values, func(value []byte) bool { return bytes.Equal(value, fields[0]) }) {
			values = append(values, fields[0])
		}
	}
	return values, nil
}

// Packages returns independent snapshots in registration order.
func (s *Service) Packages() []Package {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := slices.Clone(s.packages)
	for i, pkg := range result {
		result[i] = clonePackage(pkg)
	}
	return result
}

// Package looks up a registered package by ASCII case-insensitive name.
// The result is independent of the service's storage.
func (s *Service) Package(name string) (Package, bool) {
	if s == nil {
		return Package{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	pkg, ok := s.packageLocked(name)
	return clonePackage(pkg), ok
}

// AllowEvents returns an independently owned list of the packages this
// service is configured to serve as a notifier, in registration order.
func (s *Service) AllowEvents() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var names []string
	for _, pkg := range s.packages {
		if pkg.Notifier {
			names = append(names, pkg.Name)
		}
	}
	return names
}

func (s *Service) packageLocked(name string) (Package, bool) {
	for _, pkg := range s.packages {
		if text.CompareFold([]byte(pkg.Name), []byte(name)) == 0 {
			return pkg, true
		}
	}
	return Package{}, false
}

func clonePackage(pkg Package) Package {
	pkg.MediaTypes = slices.Clone(pkg.MediaTypes)
	return pkg
}
