package endpoint

import (
	"cmp"
	"errors"
	"math"
	"slices"
)

// Module describes a named endpoint participant. Lower priorities run first
// in receive traversals. Equal priorities follow registration order.
// Transmit and encoded hooks run in reverse receive order. All hooks are
// optional and run outside endpoint locks. Message hooks can run concurrently
// for independent operations and must not wait on endpoint closure.
type Module struct {
	Name     string
	Priority int
	Load     func(*Endpoint) error
	Start    func(*Endpoint) error
	Stop     func(*Endpoint) error
	Unload   func(*Endpoint) error

	// Receive hooks return true to stop the traversal.
	ReceiveRequest  func(*ReceiveContext) bool
	ReceiveResponse func(*ReceiveContext) bool

	// Transmit hooks run before encoding and may edit the prepared message.
	// An error vetoes the attempt and stops the traversal.
	TransmitRequest  func(*SendContext) error
	TransmitResponse func(*SendContext) error

	// Encoded hooks inspect the counted wire bytes after encoding. Treat
	// the message and bytes as read-only. An error vetoes the attempt.
	EncodedRequest  func(*SendContext) error
	EncodedResponse func(*SendContext) error
}

// ModuleID identifies one module registration on its endpoint. Zero is
// unassigned. A removed registration's identity is never reused.
type ModuleID uint64

type moduleState uint8

const (
	moduleLoading moduleState = iota
	moduleStarted
	moduleRemoving
	moduleStopped
)

type moduleRegistration struct {
	id       ModuleID
	module   Module
	state    moduleState
	pins     int
	internal bool
}

// moduleRegistry is protected by Endpoint.mu. The entries are sorted in
// receive order and include unpublished or stopped registrations. Each
// published slice is immutable so existing snapshots retain their ordering.
type moduleRegistry struct {
	nextID     ModuleID
	entries    []*moduleRegistration
	published  []*moduleRegistration
	lifecycle  int
	traversals int
}

// RegisterModule reserves a distinct name, loads and starts m, and publishes
// it only after both hooks succeed. A failed hook releases the reservation.
// Call RegisterModule outside callbacks and keep hook state valid until
// successful removal or endpoint shutdown.
func (e *Endpoint) RegisterModule(m Module) (ModuleID, error) {
	return e.registerModule(m, false)
}

func (e *Endpoint) registerModule(m Module, internal bool) (ModuleID, error) {
	reg, err := e.reserveModule(m, internal)
	if err != nil {
		return 0, err
	}

	started := false
	defer func() {
		e.mu.Lock()
		if started {
			reg.state = moduleStarted
			if !e.closing {
				e.modules.publish()
			}
		} else {
			e.modules.remove(reg)
		}
		e.modules.lifecycle--
		e.changed.Broadcast()
		e.mu.Unlock()
	}()

	if err := e.callModuleHook("load module", reg, m.Load); err != nil {
		return 0, err
	}
	if err := e.callModuleHook("start module", reg, m.Start); err != nil {
		return 0, err
	}
	started = true
	return reg.id, nil
}

func (e *Endpoint) reserveModule(m Module, internal bool) (*moduleRegistration, error) {
	if e == nil || e.done == nil {
		return nil, endpointError("register module", m.Name, ErrEndpointClosed)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, endpointError("register module", m.Name, ErrEndpointClosed)
	}
	if m.Name == "" {
		return nil, endpointError("register module", m.Name, errors.New("module requires a name"))
	}
	if slices.ContainsFunc(e.modules.entries, func(reg *moduleRegistration) bool {
		return m.Name == reg.module.Name
	}) {
		return nil, endpointError("register module", m.Name, errors.New("module name is already registered"))
	}
	if len(e.modules.entries) >= e.limits.Modules || e.modules.nextID == math.MaxUint64 {
		return nil, endpointError("register module", m.Name, ErrEndpointCapacity)
	}

	e.modules.nextID++
	reg := &moduleRegistration{id: e.modules.nextID, module: m, internal: internal}
	index, _ := slices.BinarySearchFunc(e.modules.entries, reg, compareModuleOrder)
	e.modules.entries = slices.Insert(e.modules.entries, index, reg)
	e.modules.lifecycle++
	return reg, nil
}

func compareModuleOrder(left, right *moduleRegistration) int {
	return cmp.Or(cmp.Compare(left.module.Priority, right.module.Priority), cmp.Compare(left.id, right.id))
}

// RemoveModule retires a registration from future dispatch, waits for its
// traversals, then stops and unloads it. A failed stop leaves it available
// while the endpoint is live. A failed unload preserves the stopped
// registration for retry. Call RemoveModule outside callbacks.
func (e *Endpoint) RemoveModule(id ModuleID) error {
	reg, state, err := e.retireModule(id)
	if err != nil {
		return err
	}

	removed := false
	defer func() {
		e.mu.Lock()
		if removed {
			e.modules.remove(reg)
		} else {
			reg.state = state
			if state == moduleStarted && !e.closing {
				e.modules.publish()
			}
		}
		e.modules.lifecycle--
		e.changed.Broadcast()
		e.mu.Unlock()
	}()

	if state != moduleStopped {
		if err := e.callModuleHook("stop module", reg, reg.module.Stop); err != nil {
			return err
		}
		state = moduleStopped
	}
	if err := e.callModuleHook("unload module", reg, reg.module.Unload); err != nil {
		return err
	}
	removed = true
	return nil
}

func (e *Endpoint) retireModule(id ModuleID) (*moduleRegistration, moduleState, error) {
	if e == nil || e.done == nil {
		return nil, 0, endpointError("remove module", "", ErrEndpointClosed)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, 0, endpointError("remove module", "", ErrEndpointClosed)
	}
	index := slices.IndexFunc(e.modules.entries, func(reg *moduleRegistration) bool {
		return id == reg.id
	})
	if index < 0 {
		return nil, 0, endpointError("remove module", "", errors.New("module registration was not found"))
	}
	reg := e.modules.entries[index]
	if reg.internal {
		return nil, 0, endpointError("remove module", reg.module.Name, errors.New("endpoint-owned module is retired by endpoint close"))
	}
	state := reg.state
	if state != moduleStarted && state != moduleStopped {
		return nil, 0, endpointError("remove module", reg.module.Name, errors.New("module lifecycle operation is already in progress"))
	}
	reg.state = moduleRemoving
	e.modules.lifecycle++
	if state == moduleStarted {
		e.modules.publish()
	}
	for reg.pins > 0 {
		e.changed.Wait()
	}
	return reg, state, nil
}

func (r *moduleRegistry) publish() {
	published := make([]*moduleRegistration, 0, len(r.entries))
	for _, reg := range r.entries {
		if reg.state == moduleStarted {
			published = append(published, reg)
		}
	}
	r.published = slices.Clip(published)
}

func (r *moduleRegistry) remove(reg *moduleRegistration) {
	index := slices.Index(r.entries, reg)
	r.entries = slices.Delete(r.entries, index, index+1)
}

// acquireModules borrows the current ordered read-only snapshot. Release
// exactly once after the traversal, including before calling Close or
// RemoveModule. An empty snapshot also returns a valid release function.
func (e *Endpoint) acquireModules() ([]*moduleRegistration, func()) {
	snapshot, release, _ := e.acquireOpenModules()
	return snapshot, release
}

// acquireOpenModules distinguishes a live empty registry from a closed one.
func (e *Endpoint) acquireOpenModules() ([]*moduleRegistration, func(), bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing || len(e.modules.published) == 0 {
		return nil, func() {}, !e.closing
	}
	snapshot := e.modules.published
	for _, reg := range snapshot {
		reg.pins++
	}
	e.modules.traversals++
	return snapshot, func() {
		e.mu.Lock()
		for _, reg := range snapshot {
			reg.pins--
		}
		e.modules.traversals--
		e.changed.Broadcast()
		e.mu.Unlock()
	}, true
}

func (e *Endpoint) callModuleHook(op string, reg *moduleRegistration, hook func(*Endpoint) error) error {
	if hook != nil {
		if err := hook(e); err != nil {
			return endpointError(op, reg.module.Name, err)
		}
	}
	return nil
}

// closeModules runs after endpoint admission has closed. Detaching the
// registry after its hooks and traversals drain gives this call sole access
// to the remaining registrations.
func (e *Endpoint) closeModules() error {
	e.mu.Lock()
	for e.modules.lifecycle > 0 || e.modules.traversals > 0 {
		e.changed.Wait()
	}
	entries := e.modules.entries
	e.modules.entries = nil
	e.modules.published = nil
	e.mu.Unlock()

	var failures []error
	for _, reg := range slices.Backward(entries) {
		if reg.state == moduleStopped {
			continue
		}
		if err := e.callModuleHook("stop module", reg, reg.module.Stop); err != nil {
			failures = append(failures, err)
			continue
		}
		reg.state = moduleStopped
	}
	for _, reg := range slices.Backward(entries) {
		if reg.state == moduleStopped {
			if err := e.callModuleHook("unload module", reg, reg.module.Unload); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}
