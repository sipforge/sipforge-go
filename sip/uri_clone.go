package sip

import (
	"bytes"
	"slices"
)

func (u *sipURI) clone() *sipURI {
	cloned := *u
	cloned.user = u.user.clone()
	cloned.password = u.password.clone()
	cloned.host.text = cloneURIBytes(u.host.text)
	cloned.parameters = cloneURIPairs(u.parameters)
	cloned.headers = cloneURIPairs(u.headers)
	return &cloned
}

func (c uriComponent) clone() uriComponent {
	raw := cloneURIBytes(c.raw)
	if len(c.raw) == len(c.value) {
		// In the parsed model, a decoded component differs from raw only
		// when at least one escape reduced its length.
		return uriComponent{raw: raw, value: raw}
	}
	return uriComponent{raw: raw, value: cloneURIBytes(c.value)}
}

func cloneURIPairs(pairs []uriPair) []uriPair {
	if pairs == nil {
		return nil
	}
	cloned := make([]uriPair, len(pairs))
	for i, pair := range pairs {
		cloned[i] = uriPair{
			name:     pair.name.clone(),
			value:    pair.value.clone(),
			hasValue: pair.hasValue,
		}
	}
	return cloned
}

func cloneURIBytes(value []byte) []byte {
	return slices.Clip(bytes.Clone(value))
}
