package sip

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/sipforge/sipforge-go/internal/text"
)

type telephoneURI struct {
	number     []byte
	extension  uriComponent
	isub       uriComponent
	context    uriComponent
	parameters []uriPair
}

// RFC 3966 requires +, ;, = and ? to be escaped when they are parameter data.
// Erratum 203 applies the same alphabet to ISDN subaddresses.
const telephoneParameterExtra = "[]/:&$"

// parseTelephoneURI borrows stable input from the counted span after tel:.
func parseTelephoneURI(body []byte) (*telephoneURI, error) {
	number, suffix, hasParameters := bytes.Cut(body, []byte(";"))
	if !validTelephoneNumber(number) {
		return nil, errors.New("invalid telephone URI subscriber number")
	}
	uri := telephoneURI{number: slices.Clip(number)}
	if hasParameters {
		seen := make(map[string]struct{})
		for raw := range bytes.SplitSeq(suffix, []byte(";")) {
			name, value, hasValue := bytes.Cut(raw, []byte("="))
			if !validTelephoneParameterName(name) {
				return nil, errors.New("invalid telephone URI parameter name")
			}
			key := strings.ToLower(string(name))
			if _, duplicate := seen[key]; duplicate {
				return nil, errors.New("repeated telephone URI parameter")
			}
			seen[key] = struct{}{}
			if err := uri.addTelephoneParameter(key, name, value, hasValue); err != nil {
				return nil, err
			}
		}
	}
	if err := validateTelephoneParameterPresence(number, uri.extension.raw, uri.isub.raw, uri.context.raw); err != nil {
		return nil, err
	}
	return &uri, nil
}

// constructTelephoneURI builds an independent standard value from decoded
// components. Empty extension, subaddress and context spans mean absence.
func constructTelephoneURI(number, extension, isub, context []byte, extensions []uriPair) (*telephoneURI, error) {
	if !validTelephoneNumber(number) {
		return nil, errors.New("invalid telephone URI subscriber number")
	}
	if err := validateTelephoneParameterPresence(number, extension, isub, context); err != nil {
		return nil, err
	}
	if len(extension) > 0 && !validTelephoneDigits(extension, false, false) {
		return nil, errors.New("invalid telephone URI extension")
	}
	if len(context) > 0 && !validTelephoneContext(context) {
		return nil, errors.New("invalid telephone URI phone-context")
	}
	if err := validateTelephoneExtensions(extensions); err != nil {
		return nil, err
	}

	uri := telephoneURI{number: cloneURIBytes(number)}
	if len(extension) > 0 {
		uri.extension = borrowTelephoneComponent(cloneURIBytes(extension))
	}
	if len(context) > 0 {
		uri.context = borrowTelephoneComponent(cloneURIBytes(context))
	}
	if len(isub) > 0 || len(extensions) > 0 {
		allowed := text.ASCIILetters().Union(text.ASCIIDigits()).
			Union(text.NewByteSet(uriUnreservedMarks + telephoneParameterExtra))
		if len(isub) > 0 {
			uri.isub = ownTelephoneValue(isub, allowed)
		}
		if len(extensions) > 0 {
			uri.parameters = make([]uriPair, len(extensions))
			for i, extension := range extensions {
				pair := uriPair{
					name:     borrowTelephoneComponent(cloneURIBytes(extension.name.value)),
					hasValue: extension.hasValue,
				}
				if extension.hasValue {
					pair.value = ownTelephoneValue(extension.value.value, allowed)
				}
				uri.parameters[i] = pair
			}
			sortTelephoneParameters(uri.parameters)
		}
	}
	return &uri, nil
}

func validateTelephoneParameterPresence(number, extension, isub, context []byte) error {
	if len(extension) > 0 && len(isub) > 0 {
		return errors.New("telephone URI cannot contain both ext and isub")
	}
	if telephoneGlobal(number) {
		if len(context) > 0 {
			return errors.New("global telephone URI cannot contain a phone-context")
		}
	} else if len(context) == 0 {
		return errors.New("local telephone URI requires a phone-context")
	}
	return nil
}

func validateTelephoneExtensions(extensions []uriPair) error {
	seen := make(map[string]struct{}, len(extensions))
	for _, extension := range extensions {
		name := extension.name.value
		if !validTelephoneParameterName(name) {
			return errors.New("invalid telephone URI parameter name")
		}
		key := strings.ToLower(string(name))
		switch key {
		case "ext", "isub", "phone-context":
			return errors.New("recognized telephone URI parameter requires a dedicated component")
		}
		if strings.HasPrefix(key, "m-") {
			return errors.New("unknown mandatory telephone URI parameter")
		}
		if extension.hasValue != (len(extension.value.value) > 0) {
			return errors.New("telephone URI parameter value and delimiter disagree")
		}
		if _, duplicate := seen[key]; duplicate {
			return errors.New("repeated telephone URI parameter")
		}
		seen[key] = struct{}{}
	}
	return nil
}

func ownTelephoneValue(value []byte, allowed text.ByteSet) uriComponent {
	raw := slices.Clip(appendURIComponent(nil, value, allowed))
	if len(raw) == len(value) {
		return uriComponent{raw: raw, value: raw}
	}
	return uriComponent{raw: raw, value: cloneURIBytes(value)}
}

func (u *telephoneURI) addTelephoneParameter(key string, name, value []byte, hasValue bool) error {
	if hasValue && len(value) == 0 {
		return errors.New("empty explicit telephone URI parameter value")
	}
	switch key {
	case "ext":
		if !validTelephoneDigits(value, false, false) {
			return errors.New("invalid telephone URI extension")
		}
		u.extension = borrowTelephoneComponent(value)
	case "isub":
		if !hasValue {
			return errors.New("telephone URI isub requires a value")
		}
		isub, err := parseURIComponent(value, telephoneParameterExtra)
		if err != nil {
			return fmt.Errorf("telephone URI isub: %w", err)
		}
		u.isub = isub
	case "phone-context":
		if !validTelephoneContext(value) {
			return errors.New("invalid telephone URI phone-context")
		}
		u.context = borrowTelephoneComponent(value)
	default:
		pair := uriPair{name: borrowTelephoneComponent(name), hasValue: hasValue}
		if hasValue {
			decoded, err := parseURIComponent(value, telephoneParameterExtra)
			if err != nil {
				return fmt.Errorf("telephone URI parameter value: %w", err)
			}
			pair.value = decoded
		}
		u.parameters = append(u.parameters, pair)
	}
	return nil
}

func borrowTelephoneComponent(src []byte) uriComponent {
	src = slices.Clip(src)
	return uriComponent{raw: src, value: src}
}

func validTelephoneContext(src []byte) bool {
	if telephoneGlobal(src) {
		return validTelephoneDigits(src[1:], false, true)
	}
	return validURIHostname(src)
}

func validTelephoneParameterName(name []byte) bool {
	if len(name) == 0 {
		return false
	}
	for _, b := range name {
		if !uriAlphanum(b) && b != '-' {
			return false
		}
	}
	return true
}

func validTelephoneNumber(number []byte) bool {
	if telephoneGlobal(number) {
		return validTelephoneDigits(number[1:], false, true)
	}
	return validTelephoneDigits(number, true, true)
}

func validTelephoneDigits(src []byte, local, requireSignificant bool) bool {
	if len(src) == 0 {
		return false
	}
	significant := false
	for _, b := range src {
		switch {
		case uriDigit(b), local && (uriHex(b) || b == '*' || b == '#'):
			significant = true
		case telephoneSeparator(b):
		default:
			return false
		}
	}
	return significant || !requireSignificant
}

func telephoneGlobal(src []byte) bool {
	return len(src) > 0 && src[0] == '+'
}

func telephoneSeparator(b byte) bool {
	return b == '-' || b == '.' || b == '(' || b == ')'
}

func (u *telephoneURI) clone() *telephoneURI {
	return &telephoneURI{
		number:     cloneURIBytes(u.number),
		extension:  u.extension.clone(),
		isub:       u.isub.clone(),
		context:    u.context.clone(),
		parameters: cloneURIPairs(u.parameters),
	}
}

func (u *telephoneURI) match(other *telephoneURI) bool {
	if compareTelephoneNumber(u.number, other.number) != 0 ||
		(u.extension.raw == nil) != (other.extension.raw == nil) ||
		compareTelephoneNumber(u.extension.value, other.extension.value) != 0 ||
		text.CompareFold(u.isub.value, other.isub.value) != 0 ||
		!equalTelephoneContexts(u.context.value, other.context.value) ||
		len(u.parameters) != len(other.parameters) {
		return false
	}
	if len(u.parameters) == 0 {
		return true
	}
	right := make(map[string]uriPair, len(other.parameters))
	for _, pair := range other.parameters {
		right[strings.ToLower(string(pair.name.value))] = pair
	}
	for _, pair := range u.parameters {
		candidate, ok := right[strings.ToLower(string(pair.name.value))]
		if !ok || pair.hasValue != candidate.hasValue ||
			text.CompareFold(pair.value.value, candidate.value.value) != 0 {
			return false
		}
	}
	return true
}

func equalTelephoneContexts(left, right []byte) bool {
	leftGlobal, rightGlobal := telephoneGlobal(left), telephoneGlobal(right)
	if leftGlobal != rightGlobal {
		return false
	}
	if leftGlobal {
		return compareTelephoneNumber(left, right) == 0
	}
	return text.CompareFold(left, right) == 0
}

// compareTelephoneNumber compares normalized byte sequences without creating
// a stripped copy. A leading plus is part of the normalized sequence.
func compareTelephoneNumber(left, right []byte) int {
	for {
		left, right = skipTelephoneSeparators(left), skipTelephoneSeparators(right)
		if len(left) == 0 || len(right) == 0 {
			return cmp.Compare(len(left), len(right))
		}
		if order := text.CompareFold(left[:1], right[:1]); order != 0 {
			return order
		}
		left, right = left[1:], right[1:]
	}
}

func skipTelephoneSeparators(src []byte) []byte {
	for len(src) > 0 && telephoneSeparator(src[0]) {
		src = src[1:]
	}
	return src
}

func (u *telephoneURI) write(dst []byte, protocol bool) (int, error) {
	parameters := u.parameters
	if protocol {
		if err := u.validateTelephoneProtocol(); err != nil {
			return 0, err
		}
		if len(parameters) > 1 {
			parameters = slices.Clone(parameters)
			sortTelephoneParameters(parameters)
		}
	}
	writer := u.emitTelephoneFields(sipURIWriter{remaining: dst}, parameters)
	if writer.short {
		return 0, io.ErrShortBuffer
	}
	return len(dst) - len(writer.remaining), nil
}

func (u *telephoneURI) validateTelephoneProtocol() error {
	for _, pair := range u.parameters {
		name := pair.name.value
		if len(name) >= 2 && text.CompareFold(name[:2], []byte("m-")) == 0 {
			return errors.New("unknown mandatory telephone URI parameter")
		}
	}
	return nil
}

func (u *telephoneURI) emitTelephoneFields(writer sipURIWriter, parameters []uriPair) sipURIWriter {
	writer.put([]byte("tel:"))
	writer.put(u.number)
	writeTelephoneComponent(&writer, ";ext=", u.extension)
	writeTelephoneComponent(&writer, ";isub=", u.isub)
	writeTelephoneComponent(&writer, ";phone-context=", u.context)
	for _, pair := range parameters {
		writer.put([]byte(";"))
		writer.put(pair.name.raw)
		if pair.hasValue {
			writer.put([]byte("="))
			// Parsing already verified every literal and escape for this
			// component. Reusing raw spelling retains reserved escapes.
			writer.put(pair.value.raw)
		}
	}
	return writer
}

func sortTelephoneParameters(parameters []uriPair) {
	slices.SortFunc(parameters, func(a, b uriPair) int {
		return text.CompareFold(a.name.value, b.name.value)
	})
}

func writeTelephoneComponent(writer *sipURIWriter, prefix string, component uriComponent) {
	if component.raw != nil {
		writer.put([]byte(prefix))
		writer.put(component.raw)
	}
}
