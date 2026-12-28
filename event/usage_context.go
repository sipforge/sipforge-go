package event

import "github.com/sipforge/sipforge-go"

type usageModuleData map[sipforge.ModuleID]any

func (data *usageModuleData) set(id sipforge.ModuleID, value any) error {
	if id == 0 {
		return sipforge.ErrInvalidTransaction
	}
	if _, exists := (*data)[id]; !exists && len(*data) >= packageLimit {
		return sipforge.ErrEndpointCapacity
	}
	if *data == nil {
		*data = make(usageModuleData)
	}
	(*data)[id] = value
	return nil
}

// SetModuleData stores a value scoped to this notifier and endpoint module ID.
// The value remains available after protocol retirement.
func (n *Notifier) SetModuleData(id sipforge.ModuleID, value any) error {
	if n == nil {
		return sipforge.ErrDialogState
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.data.set(id, value)
}

// ModuleData returns the notifier's value for the module, including a stored
// nil value. It is safe to inspect a retained notifier after termination.
func (n *Notifier) ModuleData(id sipforge.ModuleID) (any, bool) {
	if n == nil {
		return nil, false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	value, present := n.data[id]
	return value, present
}

// SetModuleData stores a value scoped to this subscriber and endpoint module
// ID. The value remains available after protocol retirement.
func (s *Subscriber) SetModuleData(id sipforge.ModuleID, value any) error {
	if s == nil {
		return sipforge.ErrDialogState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.set(id, value)
}

// ModuleData returns the subscriber's value for the module, including a stored
// nil value. It is safe to inspect a retained subscriber after termination.
func (s *Subscriber) ModuleData(id sipforge.ModuleID) (any, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	value, present := s.data[id]
	return value, present
}
