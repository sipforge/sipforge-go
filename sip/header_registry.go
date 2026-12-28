package sip

import (
	"errors"
	"fmt"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

// HeaderValueParser parses one isolated SIP field value. Treat the input as a
// read-only borrowed slice. Success requires consuming its full length and
// returning a valid generic Header. The result's value must remain stable for
// as long as callers use the parsed header or message. A callback installed on
// a shared Parser must support concurrent calls.
type HeaderValueParser func(value []byte) (Header, int, error)

// HeaderParserRegistration binds a parser to its full name and an optional
// alias. Names are SIP tokens and match under ASCII case folding.
type HeaderParserRegistration struct {
	Name  string
	Alias string
	Parse HeaderValueParser
}

// HeaderRegistry freezes custom header parsers for reuse across parsers. The
// zero value has no custom parsers. The registry does not own callback state.
type HeaderRegistry struct {
	entries []registeredHeaderParser
}

type registeredHeaderParser struct {
	key, fullName string
	parse         HeaderValueParser
}

// NewHeaderRegistry freezes registrations independently of the input slice.
// It rejects missing parsers, invalid names and names or aliases already used
// by another registration or a built-in parser.
func NewHeaderRegistry(registrations []HeaderParserRegistration) (*HeaderRegistry, error) {
	entries := make([]registeredHeaderParser, 0, len(registrations))
	for _, registration := range registrations {
		if registration.Parse == nil {
			return nil, fmt.Errorf("missing SIP header parser for %q", registration.Name)
		}
		if err := validateRegisteredHeaderName(registration.Name); err != nil {
			return nil, err
		}
		entry := registeredHeaderParser{key: registration.Name, fullName: registration.Name, parse: registration.Parse}
		entries = append(entries, entry)
		if registration.Alias != "" {
			if err := validateRegisteredHeaderName(registration.Alias); err != nil {
				return nil, err
			}
			entry.key = registration.Alias
			entries = append(entries, entry)
		}
	}
	slices.SortFunc(entries, func(a, b registeredHeaderParser) int {
		return text.CompareFold([]byte(a.key), []byte(b.key))
	})
	for i := 1; i < len(entries); i++ {
		if text.CompareFold([]byte(entries[i-1].key), []byte(entries[i].key)) == 0 {
			return nil, fmt.Errorf("duplicate SIP header parser name or alias %q", entries[i].key)
		}
	}
	return &HeaderRegistry{entries: entries}, nil
}

func validateRegisteredHeaderName(name string) error {
	if !validMessageToken([]byte(name)) {
		return fmt.Errorf("invalid SIP header parser name %q", name)
	}
	if classifyMessageHeader([]byte(name)) != messageHeaderGeneric {
		return fmt.Errorf("SIP header parser name %q conflicts with a built-in parser", name)
	}
	return nil
}

func (r *HeaderRegistry) lookup(name []byte) *registeredHeaderParser {
	if r == nil {
		return nil
	}
	index, found := slices.BinarySearchFunc(r.entries, name, func(entry registeredHeaderParser, key []byte) int {
		return text.CompareFold([]byte(entry.key), key)
	})
	if !found {
		return nil
	}
	return &r.entries[index]
}

func (r *registeredHeaderParser) parseValue(row *messageHeader) error {
	value := slices.Clip(row.value)
	parsed, consumed, err := r.parse(value)
	if err != nil {
		return err
	}
	if consumed != len(value) {
		return fmt.Errorf("SIP header parser consumed %d of %d value bytes", consumed, len(value))
	}
	if parsed.kind != messageHeaderGeneric || !validMessageToken(parsed.name) || !validMessageHeaderValue(parsed.value) {
		return errors.New("SIP header parser returned an invalid generic header")
	}
	row.registeredName = r.fullName
	row.value = slices.Clip(parsed.value)
	return nil
}
