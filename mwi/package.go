// Package mwi implements SIP message waiting subscriptions with
// application-owned notification content.
package mwi

import "github.com/sipforge/sipforge-go/event"

const (
	// MediaType is the RFC 3842 message-summary media type.
	MediaType = "application/simple-message-summary"

	eventName             = "message-summary"
	defaultExpires uint32 = 3600
)

// Register installs message-summary on the endpoint's event service.
// The package supports both roles, distinct forks and application
// dispatch for unsolicited out-of-dialog notifications.
func Register(service *event.Service) error {
	return service.RegisterPackage(event.Package{
		Name:              eventName,
		DefaultExpires:    defaultExpires,
		MediaTypes:        []string{MediaType},
		Notifier:          true,
		AllowForks:        true,
		UnsolicitedNotify: true,
	})
}
