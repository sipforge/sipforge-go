package presence

import (
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

const eventName = "presence"

// PackageOptions selects the standard or compatibility presence duration.
type PackageOptions struct {
	// CompatibilityExpiry selects a 600-second default and grant ceiling.
	// The zero value uses the RFC 3856 duration of 3600 seconds.
	CompatibilityExpiry bool
}

// Register installs presence on the endpoint's event service. Its ordered
// media offer is PIDF followed by legacy XPIDF.
func Register(service *event.Service, options PackageOptions) error {
	expires := uint32(3600)
	if options.CompatibilityExpiry {
		expires = 600
	}
	return service.RegisterPackage(event.Package{
		Name: eventName, DefaultExpires: expires, Notifier: true,
		MediaTypes: []string{PIDFMediaType, XPIDFMediaType},
	})
}

func selectPresenceMedia(accept []sip.Header) sip.MediaType {
	selected, _ := event.SelectNotifyMedia(accept, []event.NotifyFormat{
		{Media: sip.MediaType{Type: []byte("application"), Subtype: []byte("pidf+xml")}, AllowWildcard: true},
		{Media: sip.MediaType{Type: []byte("application"), Subtype: []byte("xpidf+xml")}},
	})
	return selected
}
