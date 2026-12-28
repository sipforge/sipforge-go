package dialogevent

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

func parseDialogDocument(root *xmltree.Element) (*Document, error) {
	names, err := dialogElementNames(root)
	if err != nil {
		return nil, err
	}
	if names[root] != "dialog-info" || len(root.Content) != 0 {
		return nil, fmt.Errorf("%w: expected a dialog-info root in %s", ErrInvalidDocument, Namespace)
	}
	state, _ := readDialogAttribute(root, "state")
	entity, _ := readDialogAttribute(root, "entity")
	if (state != "full" && state != "partial") || !validDialogURI(entity) {
		return nil, fmt.Errorf("%w: invalid root state or entity", ErrInvalidDocument)
	}
	version, _ := readDialogAttribute(root, "version")
	number, ok := dialogVersion(version)
	if !ok {
		return nil, fmt.Errorf("%w: invalid version", ErrInvalidDocument)
	}
	doc := &Document{root: root, data: DocumentData{State: state, Entity: entity, Version: number}}
	ids := make(map[string]struct{})
	for _, element := range root.Children() {
		if names[element] != "dialog" {
			continue
		}
		dialog, err := parseDialogElement(element, names)
		if err != nil {
			return nil, err
		}
		if _, exists := ids[dialog.ID]; exists {
			return nil, fmt.Errorf("%w: repeated dialog ID", ErrInvalidDocument)
		}
		ids[dialog.ID] = struct{}{}
		if doc.firstDialog == nil {
			doc.firstDialog = element
		}
		doc.data.Dialogs = append(doc.data.Dialogs, dialog)
	}
	return doc, nil
}

func parseDialogElement(element *xmltree.Element, names map[*xmltree.Element]string) (DialogInfo, error) {
	var dialog DialogInfo
	for _, attribute := range element.Attributes() {
		switch string(attribute.Name) {
		case "id":
			dialog.ID = decodeDialogXML(attribute.Value, true)
		case "call-id":
			dialog.CallID = decodeDialogXML(attribute.Value, true)
		case "local-tag":
			dialog.LocalTag = decodeDialogXML(attribute.Value, true)
		case "remote-tag":
			dialog.RemoteTag = decodeDialogXML(attribute.Value, true)
		case "direction":
			dialog.Direction = decodeDialogXML(attribute.Value, true)
			if dialog.Direction != "initiator" && dialog.Direction != "recipient" {
				return DialogInfo{}, fmt.Errorf("%w: invalid dialog direction", ErrInvalidDocument)
			}
		}
	}
	if dialog.ID == "" || len(element.Content) != 0 {
		return DialogInfo{}, fmt.Errorf("%w: expected a dialog ID and child elements", ErrInvalidDocument)
	}
	seen := make(map[string]bool, 4)
	for _, child := range element.Children() {
		name := names[child]
		switch name {
		case "state", "duration", "local", "remote":
			if seen[name] {
				return DialogInfo{}, fmt.Errorf("%w: repeated %s element", ErrInvalidDocument, name)
			}
			seen[name] = true
		default:
			continue
		}
		switch name {
		case "state":
			dialog.State = trimDialogXMLSpace(decodeDialogXML(child.Content, false))
			if !validDialogState(dialog.State) || len(child.Children()) != 0 {
				return DialogInfo{}, fmt.Errorf("%w: invalid dialog state", ErrInvalidDocument)
			}
		case "duration":
			dialog.Duration = trimDialogXMLSpace(decodeDialogXML(child.Content, false))
			if !validDialogDuration(dialog.Duration) || len(child.Children()) != 0 {
				return DialogInfo{}, fmt.Errorf("%w: invalid duration", ErrInvalidDocument)
			}
		case "local", "remote":
			participant, err := parseDialogParticipant(child, names)
			if err != nil {
				return DialogInfo{}, err
			}
			if name == "local" {
				dialog.Local = participant
			} else {
				dialog.Remote = participant
			}
		}
	}
	if !seen["state"] {
		return DialogInfo{}, fmt.Errorf("%w: missing dialog state", ErrInvalidDocument)
	}
	return dialog, nil
}

func parseDialogParticipant(element *xmltree.Element, names map[*xmltree.Element]string) (Participant, error) {
	var participant Participant
	if len(element.Content) != 0 {
		return participant, fmt.Errorf("%w: invalid participant content", ErrInvalidDocument)
	}
	for _, child := range element.Children() {
		switch names[child] {
		case "identity":
			identity := trimDialogXMLSpace(decodeDialogXML(child.Content, false))
			if !validDialogURI(identity) || len(child.Children()) != 0 {
				return Participant{}, fmt.Errorf("%w: invalid participant identity", ErrInvalidDocument)
			}
			if participant.Identity == "" {
				participant.Identity = identity
				display, present := readDialogAttribute(child, "display")
				if !present {
					display, _ = readDialogAttribute(child, "display-name")
				}
				participant.Display = display
			}
		case "target":
			target, _ := readDialogAttribute(child, "uri")
			if !validDialogURI(target) || participant.Target != "" || len(child.Content) != 0 {
				return Participant{}, fmt.Errorf("%w: invalid participant target", ErrInvalidDocument)
			}
			participant.Target = target
		}
	}
	return participant, nil
}

func readDialogAttribute(element *xmltree.Element, name string) (string, bool) {
	for _, attribute := range element.Attributes() {
		if string(attribute.Name) == name {
			return decodeDialogXML(attribute.Value, true), true
		}
	}
	return "", false
}

func trimDialogXMLSpace(value string) string { return strings.Trim(value, " \t\r\n") }

func dialogVersion(value string) (uint32, bool) {
	value = trimDialogXMLSpace(value)
	if !validDialogDuration(value) {
		return 0, false
	}
	if value[0] == '-' {
		return 0, true // Only negative zero has a nonnegative value.
	}
	version, err := strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, 32)
	return uint32(version), err == nil
}

func validDialogDuration(value string) bool {
	if value == "" {
		return false
	}
	negative := value[0] == '-'
	if negative || value[0] == '+' {
		value = value[1:]
	}
	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' || negative && value[i] != '0' {
			return false
		}
	}
	return value != ""
}

func validDialogState(value string) bool {
	switch value {
	case "trying", "proceeding", "early", "confirmed", "terminated":
		return true
	default:
		return false
	}
}

func validDialogURI(value string) bool {
	if len(value) > xmltree.MaxInputBytes {
		return false
	}
	uri, err := url.Parse(value)
	if err != nil || uri.Scheme == "" || len(value) <= len(uri.Scheme)+1 {
		return false
	}
	for i := 0; i < len(value); i++ {
		b := value[i]
		switch {
		case b == '%':
			if i+2 >= len(value) || !dialogHex(value[i+1]) || !dialogHex(value[i+2]) {
				return false
			}
			i += 2
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9',
			strings.IndexByte("-._~:/?#[]@!$&'()*+,;=", b) >= 0:
		default:
			return false
		}
	}
	switch strings.ToLower(uri.Scheme) {
	case "sip", "sips", "tel":
		parsed, err := sip.ParseURI([]byte(value), sip.URIParseOptions{})
		return err == nil && parsed.Kind() != sip.URINameAddress
	default:
		return strings.Count(value, "#") <= 1
	}
}

func dialogHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'F' || b >= 'a' && b <= 'f'
}
