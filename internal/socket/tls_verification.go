package socket

import "context"

var errTLSVerificationCapacity = tlsVerificationCapacityError{}

type tlsVerificationCapacityError struct{}

func (tlsVerificationCapacityError) Error() string { return "TLS verification capacity exhausted" }

// Each occupied slot belongs to a running verifier. A handshake can leave
// independently of its verifier, which still owns the slot until it returns.
type tlsVerificationGate chan struct{}

func (g tlsVerificationGate) run(ctx context.Context, verify TLSVerifyFunc, info TLSInfo) (verdict bool, err error) {
	if cause := context.Cause(ctx); cause != nil {
		return false, cause
	}
	select {
	case g <- struct{}{}:
	default:
		return false, errTLSVerificationCapacity
	}
	result := make(chan error, 1)
	go func() {
		err := func() error {
			defer func() { <-g }()
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return verify(ctx, info)
		}()
		result <- err
	}()
	select {
	case <-ctx.Done():
		return false, context.Cause(ctx)
	case err := <-result:
		if cause := context.Cause(ctx); cause != nil {
			return false, cause
		}
		return true, err
	}
}
