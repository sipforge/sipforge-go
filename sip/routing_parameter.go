package sip

import (
	"bytes"
	"errors"
	"net/netip"
	"slices"
	"strings"
)

// HeaderParameter is an independently owned snapshot of one SIP field
// parameter. Value retains its wire spelling, including any surrounding
// quotes. HasValue distinguishes a valueless flag.
type HeaderParameter struct {
	Name, Value []byte
	HasValue    bool
}

// ParseHeaderParameters parses a counted sequence of semicolon-prefixed
// generic SIP field parameters. It rejects duplicate names and returns
// independent values in their original order.
func ParseHeaderParameters(src []byte) ([]HeaderParameter, error) {
	var parameters []routingParameter
	if err := parseRoutingParametersInto(src, &parameters); err != nil {
		return nil, err
	}
	if err := validateRoutingParameters(parameters); err != nil {
		return nil, err
	}
	for _, parameter := range parameters {
		value := parameter.value
		if len(value) != 0 && value[0] != '"' && value[0] != '[' && bytes.IndexByte(value, ':') >= 0 {
			return nil, errors.New("SIP field parameter IPv6 literals require brackets")
		}
	}
	return snapshotRoutingParameters(parameters), nil
}

type routingParameter struct {
	name, value []byte
	hasValue    bool
}

// Keep common field parameters reusable without retaining a high-water
// parameter array for every position in a shared scratch.
const retainedRoutingParameters = 8

func resetRoutingParameters(params []routingParameter) []routingParameter {
	if cap(params) > retainedRoutingParameters {
		return nil
	}
	clear(params)
	return params[:0]
}

func parseRoutingParametersInto(src []byte, parameters *[]routingParameter) error {
	for src = bytes.TrimLeft(src, " \t"); len(src) != 0; src = bytes.TrimLeft(src, " \t") {
		if src[0] != ';' {
			return errors.New("expected SIP field parameter separator")
		}
		name, rest := takeMessageMediaToken(bytes.TrimLeft(src[1:], " \t"))
		if len(name) == 0 {
			return errors.New("missing SIP field parameter name")
		}
		param := routingParameter{name: name}
		src = bytes.TrimLeft(rest, " \t")
		if len(src) > 0 && src[0] == '=' {
			value, next, err := takeRoutingParameterValue(bytes.TrimLeft(src[1:], " \t"))
			if err != nil {
				return err
			}
			param.value, param.hasValue = value, true
			src = next
		}
		*parameters = append(*parameters, param)
	}
	return nil
}

func takeRoutingParameterValue(src []byte) (value, rest []byte, err error) {
	if len(src) > 0 && src[0] == '"' {
		_, rest, err := parseQuotedURIName(src)
		if err != nil {
			return nil, nil, errors.New("invalid quoted SIP field parameter")
		}
		return slices.Clip(src[:len(src)-len(rest)]), rest, nil
	}
	end := bytes.IndexByte(src, ';')
	if end < 0 {
		end = len(src)
	}
	value = bytes.TrimRight(src[:end], " \t")
	if !validMessageToken(value) {
		if len(value) == 0 {
			return nil, nil, errors.New("missing SIP field parameter value")
		}
		// Via received has a special bare IPv6 production. The typed
		// field parser decides where that form can appear.
		var ok bool
		if value[0] == '[' {
			_, err := parseURIHost(value)
			ok = err == nil
		} else if addr, err := netip.ParseAddr(string(value)); err == nil {
			ok = addr.Is6() && addr.Zone() == ""
		}
		if !ok {
			return nil, nil, errors.New("invalid SIP field parameter value")
		}
	}
	return slices.Clip(value), src[end:], nil
}

func validateRoutingParameters(parameters []routingParameter) error {
	if len(parameters) < 2 {
		return nil
	}
	names := make(map[string]struct{}, len(parameters))
	for _, param := range parameters {
		name := strings.ToLower(string(param.name))
		if _, exists := names[name]; exists {
			return errors.New("repeated SIP field parameter")
		}
		names[name] = struct{}{}
	}
	return nil
}

func putRoutingParameter(w *sipURIWriter, param routingParameter) {
	w.put([]byte(";"))
	w.put(param.name)
	if param.hasValue {
		w.put([]byte("="))
		w.put(param.value)
	}
}

func cloneRoutingParameters(params []routingParameter) []routingParameter {
	owned := slices.Clone(params)
	for i := range owned {
		owned[i].name = cloneURIBytes(owned[i].name)
		owned[i].value = cloneURIBytes(owned[i].value)
	}
	return owned
}

func snapshotRoutingParameters(params []routingParameter) []HeaderParameter {
	if len(params) == 0 {
		return nil
	}
	snapshot := make([]HeaderParameter, len(params))
	for i, param := range params {
		snapshot[i] = HeaderParameter{
			Name: cloneURIBytes(param.name), Value: cloneURIBytes(param.value), HasValue: param.hasValue,
		}
	}
	return snapshot
}
