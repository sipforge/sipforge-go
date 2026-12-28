package event

import (
	"context"
	"errors"
	"net/netip"
	"sync"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// NotifySendOptions configures the next hop and client transaction for a
// NOTIFY. The zero value uses endpoint route and transport selection.
type NotifySendOptions struct {
	// Transport prefers a live endpoint transport during route selection.
	// Keep it live through submission.
	Transport *sipforge.Transport
	// Peer selects an explicit next hop and requires Transport. A zero value
	// resolves the request's route.
	Peer netip.AddrPort
	// Client configures the native NOTIFY transaction.
	Client sipforge.TransactionClientOptions
	// TLSClientPolicy optionally supplies trust and client credentials for
	// outgoing TLS and must verify the selected route's reference identity.
	TLSClientPolicy *sipforge.TLSClientPolicy
	// OnWritten observes the first successful native write or a matching
	// response that proves it. It receives an owned snapshot of the body
	// after transmit hooks, or nil for a bodyless request. Configuring it
	// requires any supplied body to be cloneable. It follows the native
	// transaction callback rules.
	OnWritten func(*sip.Body)
}

// submitNotifierRequest borrows dialog and transfers out upon acceptance,
// including deferred route selection. An immediate rejection preserves out.
// onFailure receives pre-admission rejections and whether the caller's
// reference was accepted for deferred routing. Native events cover later
// transaction outcomes. onWritten observes success or matched response proof.
// prepare may update notifier metadata after routing and before native send.
func submitNotifierRequest(ctx context.Context, out *sipforge.SendContext, dialog *sipforge.Dialog, options NotifySendOptions, prepare func(*sip.Message) error, validate func(sipforge.MessageView) error, onWritten func(), onEvent sipforge.TransactionHandler, onFailure func(error, bool)) error {
	reject := func(err error) error {
		if onFailure != nil {
			onFailure(err, false)
		}
		return err
	}
	message := out.Message()
	if ctx == nil || !message.IsRequest() || string(message.Method().Token()) != "NOTIFY" || options.Client.MaxRetransmissions < 0 {
		return reject(sipforge.ErrInvalidTransaction)
	}
	if err := context.Cause(ctx); err != nil {
		return reject(err)
	}
	if options.Peer != (netip.AddrPort{}) && options.Transport == nil {
		return reject(sipforge.ErrUnsuitableTransport)
	}
	dialog = dialog.Retain()
	if dialog == nil {
		return reject(sipforge.ErrInvalidDialog)
	}
	held, preferred := out.Retain(), options.Transport.Retain()
	if options.Transport != nil && preferred == nil {
		held.Release()
		dialog.Release()
		return reject(sipforge.ErrUnsuitableTransport)
	}

	submission := &notifierSubmission{original: out}
	complete := func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
		defer dialog.Release()
		defer preferred.Release()
		if err == nil && prepare != nil {
			err = prepare(held.Message())
		}
		if err == nil {
			var tx *sipforge.Transaction
			tx, err = dialog.SendRequest(ctx, held, sipforge.DialogSendOptions{
				Transport: transport, Peer: peer, Client: options.Client, ValidateRequest: validate,
				OnWritten: func() {
					// The callback publishes ownership. The API return reports rejection.
					_ = submission.result()
					if onWritten != nil {
						onWritten()
					}
				},
			}, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
				_ = submission.result()
				if onEvent != nil {
					onEvent(tx, event)
				}
			})
			tx.Release()
		}
		if err != nil {
			if _, restoreErr := held.RestoreRequestRoute(); restoreErr != nil {
				err = errors.Join(err, restoreErr)
			}
			held.Release()
			submission.reject(err, onFailure)
		}
	}
	route := subscriptionRequestRoute{peer: options.Peer, tls: options.TLSClientPolicy, hidden: options.Client.EnableHiddenRoutes}
	if err := locateSubscriptionRequest(ctx, dialog.Endpoint(), held, preferred, route, complete); err != nil {
		complete(nil, netip.AddrPort{}, err)
	}
	return submission.result()
}

// The API return and routing callback compete to publish ownership. Native
// events and write callbacks can run before SendRequest returns.
type notifierSubmission struct {
	mu       sync.Mutex
	original *sipforge.SendContext
	err      error
	rejected <-chan struct{}
}

func (submission *notifierSubmission) result() error {
	submission.mu.Lock()
	if submission.original != nil {
		submission.original.Release()
		submission.original = nil
	}
	err, rejected := submission.err, submission.rejected
	submission.mu.Unlock()
	if rejected != nil {
		// Finish releasing the caller's submission slot before returning it.
		<-rejected
	}
	return err
}

func (submission *notifierSubmission) reject(err error, notify func(error, bool)) {
	var rejected chan struct{}
	submission.mu.Lock()
	accepted := submission.original == nil
	if !accepted {
		rejected = make(chan struct{})
		submission.err, submission.original, submission.rejected = err, nil, rejected
	}
	submission.mu.Unlock()
	if rejected != nil {
		defer close(rejected)
	}
	if notify != nil {
		notify(err, accepted)
	}
}
