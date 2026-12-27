package event

import "context"

// Set up cancellation propagation outside the usage lock. Canceling the
// owned child can remove it from its standard parent synchronously. Removing
// the bridge from the caller may invoke an application stop function, so do
// that on the child's after-cancellation callback.
func subscriptionSendContext(parent context.Context) (context.Context, context.CancelFunc) {
	bridge, detach := context.WithCancel(parent)
	owned, cancel := context.WithCancel(bridge)
	context.AfterFunc(owned, detach)
	return owned, cancel
}
