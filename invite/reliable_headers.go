package invite

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func putReliableProvisional(message *sip.Message, seq uint32) error {
	if seq == 0 || message.StatusCode() <= 100 || message.StatusCode() >= 200 {
		return sipforge.ErrInvalidTransaction
	}
	row, err := sip.NewGenericUintHeader([]byte("RSeq"), uint64(seq))
	if err != nil {
		return err
	}
	if err := replaceReliabilityField(message, row); err != nil {
		return err
	}
	return setReliableToken(message, sip.HeaderRequire, "Require", reliabilityOption, true)
}

func clearReliableProvisional(message *sip.Message) error {
	if err := removeReliabilityField(message, []byte("RSeq")); err != nil {
		return err
	}
	return setReliableToken(message, sip.HeaderRequire, "Require", reliabilityOption, false)
}

func parseReliableProvisional(message sipforge.MessageView) (uint32, bool, error) {
	if code := message.StatusCode(); code <= 100 || code >= 200 {
		return 0, false, nil
	}
	if !hasReliableToken(message, sip.HeaderRequire, reliabilityOption) {
		return 0, false, nil
	}
	value, err := reliableField(message, "RSeq")
	if err != nil {
		return 0, true, err
	}
	seq, err := strconv.ParseUint(string(value), 10, 32)
	if err != nil || seq == 0 {
		return 0, true, fmt.Errorf("%w: invalid RSeq", sipforge.ErrInvalidTransaction)
	}
	return uint32(seq), true, nil
}

func parseRAck(message sipforge.MessageView) (rseq, cseq uint32, method sip.Method, err error) {
	value, err := reliableField(message, "RAck")
	if err != nil {
		return 0, 0, sip.Method{}, err
	}
	tokens := strings.FieldsFunc(string(value), func(r rune) bool { return r == ' ' || r == '\t' })
	if len(tokens) != 3 {
		return 0, 0, sip.Method{}, fmt.Errorf("%w: invalid RAck tuple", sipforge.ErrInvalidTransaction)
	}
	r, rerr := strconv.ParseUint(tokens[0], 10, 32)
	c, cerr := strconv.ParseUint(tokens[1], 10, 31)
	method, err = sip.NewMethod([]byte(tokens[2]))
	if r == 0 || rerr != nil || cerr != nil || err != nil {
		return 0, 0, sip.Method{}, fmt.Errorf("%w: invalid RAck tuple", sipforge.ErrInvalidTransaction)
	}
	return uint32(r), uint32(c), method, nil
}

func setPRACKRAck(message *sip.Message, rseq, cseq uint32) error {
	if rseq == 0 || !reliableMethod(message.Method()) {
		return sipforge.ErrInvalidTransaction
	}
	row, err := sip.NewGenericHeader([]byte("RAck"), fmt.Appendf(nil, "%d %d INVITE", rseq, cseq))
	if err != nil {
		return err
	}
	for {
		_, removed, err := message.RemoveHeaderByType(sip.HeaderContact, 0)
		if err != nil {
			return err
		}
		if !removed {
			break
		}
	}
	return replaceReliabilityField(message, row)
}

func reliableField(message sipforge.MessageView, name string) ([]byte, error) {
	var value []byte
	found := false
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !strings.EqualFold(string(row.WireName()), name) {
			continue
		}
		if found {
			return nil, fmt.Errorf("%w: repeated %s", sipforge.ErrInvalidTransaction, name)
		}
		value = bytes.Trim(row.Value(), " \t")
		found = true
	}
	if !found {
		return nil, fmt.Errorf("%w: missing %s", sipforge.ErrInvalidTransaction, name)
	}
	return value, nil
}

func replaceReliabilityField(message *sip.Message, field sip.Header) error {
	if err := removeReliabilityField(message, field.WireName()); err != nil {
		return err
	}
	return message.AppendHeader(field)
}

func removeReliabilityField(message *sip.Message, name []byte) error {
	for i := message.HeaderCount() - 1; i >= 0; i-- {
		row, _ := message.HeaderAt(i)
		if bytes.EqualFold(row.WireName(), name) {
			if _, _, err := message.RemoveHeaderByType(row.Type(), i); err != nil {
				return err
			}
		}
	}
	return nil
}
