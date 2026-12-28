package invite

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	recvInfoField            = "Recv-Info"
	recvInfoSetBytes         = 16 << 10
	trickleOptionRowCapacity = 32 // SIP typed option-list row capacity.
)

type trickleWire struct {
	supported, required bool
	peer                sipforge.CapabilitySupport
	recv                InfoPackageSet
}

func parseTrickleWire(message sipforge.MessageView) (trickleWire, error) {
	if message == nil {
		return trickleWire{}, fmt.Errorf("%w: missing SIP message", ErrInvalidTrickleICE)
	}
	var wire trickleWire
	var supportedPresent, unsupported bool
	var infoNames map[string]struct{}
	var recvErr error
	remaining := recvInfoSetBytes
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		name := row.WireName()
		switch {
		case isTrickleOptionField(name, sip.HeaderSupported):
			supportedPresent = true
			wire.supported = wire.supported || hasTrickleToken(row.Value())
		case isTrickleOptionField(name, sip.HeaderRequire):
			wire.required = wire.required || hasTrickleToken(row.Value())
		case isTrickleOptionField(name, sip.HeaderUnsupported):
			unsupported = unsupported || hasTrickleToken(row.Value())
		case recvErr == nil && bytes.EqualFold(name, []byte(recvInfoField)):
			value := row.Value()
			if len(value) > remaining {
				recvErr = recvInfoLimitError()
				continue
			}
			remaining -= len(value)
			if infoNames == nil {
				infoNames = make(map[string]struct{})
			}
			if !parseRecvInfoRow(value, infoNames) {
				recvErr = fmt.Errorf("%w: malformed Recv-Info", ErrInvalidTrickleICE)
			}
		}
	}
	switch {
	case wire.supported || wire.required:
		wire.peer = sipforge.CapabilitySupported
	case supportedPresent || unsupported:
		wire.peer = sipforge.CapabilityUnsupported
	}
	if recvErr == nil && infoNames != nil {
		wire.recv, recvErr = canonicalRecvInfo(infoNames)
	}
	return wire, recvErr
}

func isTrickleOptionField(name []byte, kind sip.HeaderType) bool {
	switch kind {
	case sip.HeaderSupported:
		return isTimerSupportedName(name)
	case sip.HeaderRequire:
		return bytes.EqualFold(name, []byte("Require"))
	case sip.HeaderUnsupported:
		return bytes.EqualFold(name, []byte("Unsupported"))
	default:
		return false
	}
}

func hasTrickleToken(value []byte) bool {
	for entry := range bytes.SplitSeq(value, []byte(",")) {
		if bytes.EqualFold(bytes.Trim(entry, " \t"), []byte(trickleOption)) {
			return true
		}
	}
	return false
}

func setTrickleOption(message *sip.Message, kind sip.HeaderType, enabled bool) error {
	var field string
	switch kind {
	case sip.HeaderSupported:
		field = "Supported"
	case sip.HeaderRequire:
		field = "Require"
	case sip.HeaderUnsupported:
		field = "Unsupported"
	default:
		return fmt.Errorf("%w: invalid option field for trickle-ice", ErrInvalidTrickleICE)
	}
	if message == nil {
		return fmt.Errorf("%w: missing SIP message", ErrInvalidTrickleICE)
	}

	type optionEdit struct {
		index int
		kind  sip.HeaderType
		rows  []sip.Header
	}
	var edits []optionEdit
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !isTrickleOptionField(row.WireName(), kind) {
			continue
		}
		value := row.Value()
		if !hasTrickleToken(value) && bytes.Count(value, []byte(",")) < trickleOptionRowCapacity {
			continue
		}
		edit := optionEdit{index: i, kind: row.Type()}
		var entries [][]byte
		for token := range bytes.SplitSeq(value, []byte(",")) {
			token = bytes.Trim(token, " \t")
			if !bytes.EqualFold(token, []byte(trickleOption)) {
				entries = append(entries, token)
			}
		}
		// Each typed row must fit the SIP codec's list capacity. A
		// generic oversized row would be truncated when encoded.
		for chunk := range slices.Chunk(entries, trickleOptionRowCapacity) {
			replacement, _, err := sip.ParseHeaderValue(row.WireName(), bytes.Join(chunk, []byte(", ")))
			if err != nil {
				return fmt.Errorf("%w: malformed %s list: %w", ErrInvalidTrickleICE, field, err)
			}
			edit.rows = append(edit.rows, replacement)
		}
		edits = append(edits, edit)
	}
	for _, edit := range slices.Backward(edits) {
		if len(edit.rows) == 0 {
			if _, _, err := message.RemoveHeaderByType(edit.kind, edit.index); err != nil {
				return err
			}
		} else if err := message.ReplaceHeader(edit.index, edit.rows[0]); err != nil {
			return err
		}
	}
	for _, edit := range edits {
		if len(edit.rows) > 1 {
			for _, row := range edit.rows[1:] {
				if err := message.AppendHeader(row); err != nil {
					return err
				}
			}
		}
	}
	if !enabled {
		return nil
	}
	row, _, err := sip.ParseHeaderValue([]byte(field), []byte(trickleOption))
	if err != nil {
		return err
	}
	return message.AppendHeader(row)
}

func normalizeRecvInfo(packages []string) (InfoPackageSet, error) {
	if packages == nil {
		return InfoPackageSet{}, nil
	}
	names := make(map[string]struct{})
	remaining := recvInfoSetBytes
	for i, name := range packages {
		if i != 0 {
			remaining -= len(", ")
		}
		if len(name) > remaining {
			return InfoPackageSet{}, recvInfoLimitError()
		}
		remaining -= len(name)
		if !validTimerToken([]byte(name)) {
			return InfoPackageSet{}, fmt.Errorf("%w: malformed Recv-Info package name", ErrInvalidTrickleICE)
		}
		if _, exists := names[name]; !exists {
			names[strings.Clone(name)] = struct{}{}
		}
	}
	return canonicalRecvInfo(names)
}

func canonicalRecvInfo(names map[string]struct{}) (InfoPackageSet, error) {
	if len(names) == 0 {
		return InfoPackageSet{Present: true, Packages: []string{}}, nil
	}
	remaining := recvInfoSetBytes - len(", ")*(len(names)-1)
	for name := range names {
		if len(name) > remaining {
			return InfoPackageSet{}, recvInfoLimitError()
		}
		remaining -= len(name)
	}
	return InfoPackageSet{Present: true, Packages: slices.Sorted(maps.Keys(names))}, nil
}

func recvInfoLimitError() error {
	return fmt.Errorf("%w: Recv-Info exceeds the package set byte limit", ErrInvalidTrickleICE)
}

func sameRecvInfo(a, b InfoPackageSet) bool {
	return a.Present == b.Present && slices.Equal(a.Packages, b.Packages)
}

func writeRecvInfo(message *sip.Message, set InfoPackageSet) error {
	if message == nil {
		return fmt.Errorf("%w: missing SIP message", ErrInvalidTrickleICE)
	}
	var row sip.Header
	if set.Present {
		canonical, err := normalizeRecvInfo(set.Packages)
		if err != nil {
			return err
		}
		values := make([][]byte, len(canonical.Packages))
		for i, name := range canonical.Packages {
			values[i] = []byte(name)
		}
		row, err = sip.NewGenericListHeader([]byte(recvInfoField), values)
		if err != nil {
			return err
		}
	}
	if err := removeReliabilityField(message, []byte(recvInfoField)); err != nil {
		return err
	}
	if !set.Present {
		return nil
	}
	return message.AppendHeader(row)
}

func parseRecvInfoRow(value []byte, names map[string]struct{}) bool {
	if len(bytes.Trim(value, " \t")) == 0 {
		return true
	}
	var quoted bool
	start := 0
	for i := 0; i < len(value); i++ {
		switch b := value[i]; {
		case quoted && b == '\\':
			i++
		case b == '"':
			quoted = !quoted
		case !quoted && b == ',':
			if !parseRecvInfoPackage(value[start:i], names) {
				return false
			}
			start = i + 1
		}
	}
	return !quoted && parseRecvInfoPackage(value[start:], names)
}

func parseRecvInfoPackage(value []byte, names map[string]struct{}) bool {
	rawName, rest, more := bytes.Cut(value, []byte(";"))
	name := bytes.Trim(rawName, " \t")
	if !validTimerToken(name) {
		return false
	}
	var parameters map[string]struct{}
	if more {
		parameters = make(map[string]struct{})
	}
	for more {
		rest = bytes.TrimLeft(rest, " \t")
		end := bytes.IndexAny(rest, " \t=;")
		if end < 0 {
			end = len(rest)
		}
		key := rest[:end]
		if !validTimerToken(key) {
			return false
		}
		parameterName := strings.ToLower(string(key))
		if _, duplicate := parameters[parameterName]; duplicate {
			return false
		}
		parameters[parameterName] = struct{}{}
		rest = bytes.TrimLeft(rest[end:], " \t")
		if len(rest) != 0 && rest[0] == '=' {
			var parameter []byte
			parameter, rest = takeTimerParameterValue(bytes.TrimLeft(rest[1:], " \t"))
			if len(parameter) == 0 {
				return false
			}
		}
		rest = bytes.TrimLeft(rest, " \t")
		more = len(rest) != 0
		if more {
			if rest[0] != ';' {
				return false
			}
			rest = rest[1:]
		}
	}
	if _, found := names[string(name)]; !found {
		names[string(name)] = struct{}{}
	}
	return true
}
