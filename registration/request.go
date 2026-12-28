package registration

import (
	"bytes"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
)

// PrepareRegister creates an independent, bodyless REGISTER. Preparation
// leaves the next CSeq unchanged and emits no traffic. Release the returned
// reference if it stays unsent.
func (r *Client) PrepareRegister(mode Mode) (*sipforge.SendContext, error) {
	const op = "prepare REGISTER"
	if err := r.prepareConfigurationEdit(); err != nil {
		return nil, endpointError(op, "", err)
	}
	r.mu.Lock()
	if r.destroyed {
		r.mu.Unlock()
		return nil, endpointError(op, "", ErrDestroyed)
	}
	// Configuration edits replace slices and values rather than changing the
	// published backing storage, so this snapshot remains readable during preparation.
	cfg, cseq := r.config, r.nextCSeq
	r.mu.Unlock()

	out, err := r.prepareRegister(cfg, cseq, mode)
	return out, endpointError(op, "", err)
}

func (r *Client) prepareRegister(cfg registrationConfiguration, cseq uint32, mode Mode) (*sipforge.SendContext, error) {
	contacts, expiry, removals, err := cfg.registrationBindings(mode)
	if err != nil {
		return nil, err
	}
	method, _ := sip.BorrowMethod([]byte("REGISTER"))
	out, err := r.endpoint.NewRequest(sipforge.RequestSpec{
		Method: method, Target: cfg.registrar, From: cfg.from, To: cfg.to,
		CallIDText: []byte(r.callID), CSeq: cseq, HasCSeq: true,
	})
	if err != nil {
		return nil, err
	}
	if err := appendRegistrationFields(out.Message(), contacts, expiry, cfg.routes, cfg.extra); err != nil {
		out.Release()
		return nil, err
	}
	r.port.BindDraft(out, cfg.registrar, &registrationDraft{
		client: r, registrar: cfg.registrar, mode: mode, removals: removals,
		marker: cfg.marker,
	})
	return out, nil
}

func (cfg registrationConfiguration) registrationBindings(mode Mode) ([]sip.Header, Expiry, []registrationRemoval, error) {
	switch mode {
	case Update:
		contacts := slices.Clone(cfg.contacts)
		for _, removal := range cfg.removals {
			contacts = append(contacts, removal.header)
		}
		return contacts, cfg.expires, cfg.removals, nil
	case Unregister:
		if len(cfg.contacts) == 0 {
			return nil, Expiry{}, nil, ErrInvalidRequest
		}
		if err := validateRegistrationContactSchemes(cfg.registrar, cfg.from, cfg.to, cfg.contacts, nil); err != nil {
			return nil, Expiry{}, nil, err
		}
		contacts := slices.Clone(cfg.contacts)
		for i, header := range contacts {
			address, _ := header.Address()
			if expires, _ := address.Expires(); expires != 0 {
				replacement, err := replaceRegistrationContactExpiry(header, 0)
				if err != nil {
					return nil, Expiry{}, nil, err
				}
				contacts[i] = replacement
			}
		}
		return contacts, Expiry{Present: true}, nil, nil
	case UnregisterAll:
		wildcard, err := requestfields.Parse([]byte("Contact"), []byte("*"))
		if err != nil {
			return nil, Expiry{}, nil, err
		}
		return []sip.Header{wildcard}, Expiry{Present: true}, cfg.removals, nil
	default:
		return nil, Expiry{}, nil, ErrInvalidRequest
	}
}

func appendRegistrationFields(message *sip.Message, contacts []sip.Header, expiry Expiry, routes, extra []sip.Header) error {
	for _, header := range contacts {
		if err := message.AppendHeader(header); err != nil {
			return err
		}
	}
	if expiry.Present {
		var scratch [10]byte
		value := strconv.AppendUint(scratch[:0], uint64(expiry.Seconds), 10)
		header, err := requestfields.Parse([]byte("Expires"), value)
		if err != nil {
			return err
		}
		if err := message.AppendHeader(header); err != nil {
			return err
		}
	}
	for _, rows := range [][]sip.Header{routes, extra} {
		for _, header := range rows {
			if err := message.AppendHeader(header); err != nil {
				return err
			}
		}
	}
	return nil
}

func replaceRegistrationContactExpiry(header sip.Header, seconds uint32) (sip.Header, error) {
	address, ok := header.Address()
	if header.Type() != sip.HeaderContact || !ok || address.Wildcard() {
		return sip.Header{}, ErrInvalidURI
	}
	name := bytes.Clone(header.WireName())
	if _, present := address.Expires(); !present {
		value := append(bytes.Clone(header.Value()), ";expires="...)
		value = strconv.AppendUint(value, uint64(seconds), 10)
		return requestfields.Parse(name, value)
	}
	value, err := renderRegistrationContactAddress(header, address)
	if err != nil {
		return sip.Header{}, err
	}
	for _, parameter := range address.Parameters() {
		value = append(value, ';')
		value = append(value, parameter.Name...)
		if bytes.EqualFold(parameter.Name, []byte("expires")) {
			value = strconv.AppendUint(append(value, '='), uint64(seconds), 10)
		} else if parameter.HasValue {
			value = append(value, '=')
			value = append(value, parameter.Value...)
		}
	}
	return requestfields.Parse(name, value)
}

func renderRegistrationContactAddress(header sip.Header, address *sip.AddressHeader) ([]byte, error) {
	nameAddress := sip.NewNameAddress()
	if err := nameAddress.SetNameAddress(address.DisplayName(), address.URI()); err != nil {
		return nil, err
	}
	// Preserve all URI components in the prepared value. Wire serialization
	// applies the REGISTER Contact rules at the normal message boundary.
	return renderRegistrationURI(nameAddress, len(header.Value()), sip.SIPURIWriteOptions{})
}

func renderRegistrationURI(uri *sip.URI, size int, options sip.SIPURIWriteOptions) ([]byte, error) {
	size = max(1, size)
	for {
		value := make([]byte, size)
		n, err := uri.WriteToBuffer(value, options)
		if !errors.Is(err, io.ErrShortBuffer) {
			return value[:n], err
		}
		if size > math.MaxInt/2 {
			return nil, sipforge.ErrEndpointCapacity
		}
		size *= 2
	}
}
