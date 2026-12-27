package endpoint

import "sync"

// PendingTransportReport follows the transport of one accepted stateful
// request. Supply a zero-value report when opting in. Its methods may be
// called concurrently. Do not copy a report after first use.
type PendingTransportReport struct {
	mu        sync.Mutex
	claimed   bool
	released  bool
	transport *Transport
}

// WithTransport calls use with the current transport borrowed for the
// callback. The callback runs without report or endpoint locks. Use Retain
// for an independently owned handle. It returns false when no attempt has a
// reportable transport or use is nil.
func (report *PendingTransportReport) WithTransport(use func(*Transport)) bool {
	if report == nil || use == nil {
		return false
	}
	report.mu.Lock()
	current := report.transport
	if current == nil {
		report.mu.Unlock()
		return false
	}
	held, err := current.state.endpoint.holdStatelessTransport(current)
	report.mu.Unlock()
	if err != nil {
		return false
	}
	defer held.Release()
	scope := &Transport{state: held.state, scoped: true, udpBinding: held.udpBinding}
	defer func() { *scope = Transport{} }()
	use(scope)
	return true
}

// Release ends reporting and drops its transport hold. It may be called
// repeatedly and does not end the request. An in-progress WithTransport
// callback keeps its own hold until it returns.
func (report *PendingTransportReport) Release() {
	if report == nil {
		return
	}
	report.mu.Lock()
	report.released = true
	held := report.transport
	report.transport = nil
	report.mu.Unlock()
	held.Release()
}

func (report *PendingTransportReport) claim() bool {
	if report == nil {
		return true
	}
	report.mu.Lock()
	defer report.mu.Unlock()
	if report.claimed || report.released {
		return false
	}
	report.claimed = true
	return true
}

func (report *PendingTransportReport) abandon() {
	if report == nil {
		return
	}
	report.mu.Lock()
	report.claimed = false
	report.mu.Unlock()
}

func (report *PendingTransportReport) set(transport *Transport) {
	if report == nil || transport == nil || transport.state == nil {
		return
	}
	next, err := transport.state.endpoint.holdStatelessTransport(transport)
	if err != nil {
		return
	}
	report.mu.Lock()
	if report.released {
		report.mu.Unlock()
		next.Release()
		return
	}
	previous := report.transport
	report.transport = next
	report.mu.Unlock()
	previous.Release()
}

func (report *PendingTransportReport) clear() {
	if report == nil {
		return
	}
	report.mu.Lock()
	previous := report.transport
	report.transport = nil
	report.mu.Unlock()
	previous.Release()
}
