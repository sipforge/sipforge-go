package sip

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/internal/text"
)

// MediaMatchMode controls which media parameters participate in a comparison.
type MediaMatchMode uint8

const (
	// MediaTypeOnly compares just the type and subtype.
	MediaTypeOnly MediaMatchMode = iota
	// MediaSharedParameters compares parameters whose names occur in both values.
	MediaSharedParameters
	// MediaAllParameters requires identical parameter names and values.
	MediaAllParameters
)

// Match compares media type, subtype and parameter names using ASCII case
// folding. Parameter value bytes compare exactly. Parameter order has no
// effect, and repeated occurrences are counted in a parameter comparison.
// An unsupported mode returns false.
func (m MediaType) Match(other MediaType, mode MediaMatchMode) bool {
	if text.CompareFold(m.Type, other.Type) != 0 ||
		text.CompareFold(m.Subtype, other.Subtype) != 0 {
		return false
	}
	switch mode {
	case MediaTypeOnly:
		return true
	case MediaSharedParameters:
		if len(m.Parameters) == 0 || len(other.Parameters) == 0 {
			return true
		}
	case MediaAllParameters:
		if len(m.Parameters) != len(other.Parameters) {
			return false
		}
	default:
		return false
	}
	if slices.EqualFunc(m.Parameters, other.Parameters, func(a, b MediaParameter) bool {
		return text.CompareFold(a.Name, b.Name) == 0 && bytes.Equal(a.Value, b.Value)
	}) {
		return true
	}
	left, right := countMediaParameters(m.Parameters), countMediaParameters(other.Parameters)
	for name, values := range left {
		matching, found := right[name]
		if !found && mode == MediaSharedParameters {
			continue
		}
		if !found || !maps.Equal(values, matching) {
			return false
		}
	}
	return true
}

func countMediaParameters(params []MediaParameter) map[string]map[string]int {
	counts := make(map[string]map[string]int, len(params))
	for _, param := range params {
		name := foldMediaParameterName(param.Name)
		values := counts[name]
		if values == nil {
			values = make(map[string]int)
			counts[name] = values
		}
		values[string(param.Value)]++
	}
	return counts
}

func foldMediaParameterName(name []byte) string {
	for i, b := range name {
		if b < 'A' || b > 'Z' {
			continue
		}
		var folded strings.Builder
		folded.Grow(len(name))
		folded.Write(name[:i])
		for _, b := range name[i:] {
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			folded.WriteByte(b)
		}
		return folded.String()
	}
	return string(name)
}

func parseEntityContentType(src []byte, dst *entityHeaderValue) error {
	return parseMessageMediaTypeInto(src, &dst.media, &dst.mediaParams)
}

func writeEntityContentType(w *sipURIWriter, value *entityHeaderValue) error {
	if err := validateRoutingParameters(value.mediaParams); err != nil {
		return err
	}
	w.put(value.media.major)
	w.put([]byte("/"))
	w.put(value.media.subtype)
	for _, param := range value.mediaParams {
		putRoutingParameter(w, param)
	}
	return nil
}

// Decoded values can contain ASCII controls from quoted pairs, apart from
// CR and LF which cannot be expressed as quoted pairs in SIP.
func validDecodedMediaParameter(value []byte) bool {
	return !bytes.ContainsAny(value, "\r\n") && utf8.Valid(value)
}

func putQuotedMediaValue(w *sipURIWriter, value []byte) {
	w.put([]byte{'"'})
	begin := 0
	for i, b := range value {
		if b == '"' || b == '\\' || b == 0x7f || b < ' ' && b != '\t' {
			w.put(value[begin:i])
			w.put([]byte{'\\'})
			begin = i
		}
	}
	w.put(value[begin:])
	w.put([]byte{'"'})
}
