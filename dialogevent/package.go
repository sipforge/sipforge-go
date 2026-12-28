// Package dialogevent implements SIP dialog event subscriptions and
// dialog-info documents.
package dialogevent

import "github.com/sipforge/sipforge-go/event"

const eventName = "dialog"

// PackageOptions selects the initial subscription duration.
type PackageOptions struct {
	// CompatibilityExpiry uses 600 seconds. The zero value uses the RFC 4235
	// all-dialog duration of 3600 seconds.
	CompatibilityExpiry bool
}

// Register installs dialog on the endpoint's event service. Dialog
// subscriptions support distinct forks and advertise application/dialog-info+xml.
func Register(service *event.Service, options PackageOptions) error {
	expires := uint32(3600)
	if options.CompatibilityExpiry {
		expires = 600
	}
	return service.RegisterPackage(event.Package{
		Name:           eventName,
		DefaultExpires: expires,
		MediaTypes:     []string{MediaType},
		Notifier:       true,
		AllowForks:     true,
	})
}
