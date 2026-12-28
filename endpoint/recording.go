package endpoint

import "github.com/sipforge/sipforge-go/sip"

// EnableSIPREC advertises SIP recording support on this endpoint. Recording
// verification and session creation remain explicit application actions.
// Call outside endpoint callbacks. Repeated enablement is safe.
func (e *Endpoint) EnableSIPREC() error {
	const op = "enable SIP recording"
	if e == nil || e.done == nil {
		return endpointError(op, "", ErrEndpointClosed)
	}
	index, name := endpointCapabilityIndex(sip.HeaderSupported)
	tag := []byte("siprec")
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return endpointError(op, "", ErrEndpointClosed)
	}
	if e.recordingEnabled {
		e.mu.Unlock()
		return nil
	}
	values, _ := e.capabilities[index].ListValues()
	if !hasEndpointCapabilityValue(values, tag, true) {
		header, err := appendEndpointCapabilityValues(name, values, [][]byte{tag}, e.limits.CapabilityItems)
		if err != nil {
			e.mu.Unlock()
			e.logUntracedDiagnosticError(LogWarn, "recording", "enable", "SIP recording enablement rejected", err)
			return endpointError(op, "", err)
		}
		e.capabilities[index] = header
	}
	e.recordingEnabled = true
	e.mu.Unlock()
	e.logger.LogUntraced(LogInfo, "recording", "enable", "SIP recording enabled")
	return nil
}
