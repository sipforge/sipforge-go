package dns

import (
	"encoding/binary"
	"io"
)

// WriteQuery writes one recursive Internet-class question to dst, with no
// resource records. Names use dotted presentation with an optional final
// dot and DNS escapes. A single dot supplies the root name. Type numbers
// and label case are preserved. Failure returns zero and leaves dst intact.
func WriteQuery(dst []byte, id uint16, name string, questionType Type) (int, error) {
	var needed [maxWireName]byte
	length, err := encodeQueryName(&needed, name)
	if err != nil {
		return 0, err
	}
	size := packetHeaderSize + length + 4
	if len(dst) < size {
		return 0, io.ErrShortBuffer
	}
	clear(dst[:packetHeaderSize])
	binary.BigEndian.PutUint16(dst[0:2], id)
	binary.BigEndian.PutUint16(dst[2:4], FlagRecursionDesired)
	binary.BigEndian.PutUint16(dst[4:6], 1)
	copy(dst[packetHeaderSize:], needed[:length])
	rest := dst[packetHeaderSize+length : size]
	binary.BigEndian.PutUint16(rest[:2], uint16(questionType))
	binary.BigEndian.PutUint16(rest[2:], uint16(ClassIN))
	return size, nil
}
