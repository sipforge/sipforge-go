package transport

// StateEvent identifies a lifecycle transition on a transport.
type StateEvent uint8

const (
	// StateShutdown reports withdrawal from endpoint registration.
	StateShutdown StateEvent = iota + 1
	// StateDestroyed reports final release after the socket has closed.
	StateDestroyed
	// StateConnected reports successful stream establishment.
	StateConnected
	// StateDisconnected reports terminal stream disconnection.
	StateDisconnected
)

// SendResult describes the local outcome of a submitted message.
// Count is the nonnegative number of bytes accepted by the transport.
type SendResult struct {
	Count int
	Err   error
}
