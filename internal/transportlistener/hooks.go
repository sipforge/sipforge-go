// Package transportlistener owns the native accept work and shutdown of
// the endpoint's TCP and TLS listeners.
package transportlistener

// Hooks connects native listener retirement to the owning endpoint factory.
type Hooks struct {
	Withdraw  func()
	Closed    func()
	Done      func()
	WrapClose func(error) error
}
