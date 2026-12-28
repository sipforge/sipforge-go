package transport

import (
	"errors"
	"io"
	"time"
)

var errWebSocketMaskDirection = errors.New("incorrect WebSocket frame mask direction")

// webSocketFrameReader watches frame headers as the backend reads them.
// A partial header starts a deadline. Idle reads before the first byte and
// payload reads use the connection owner's separate limits. The reader also
// extends the backend's mask check to inbound server frames.
type webSocketFrameReader struct {
	input       io.Reader
	setDeadline func(time.Time) error
	timeout     time.Duration
	check       webSocketMaskCheck
}

func (r *webSocketFrameReader) Read(p []byte) (int, error) {
	if r.check.failed {
		return 0, errWebSocketMaskDirection
	}
	wasPartial, previous := r.check.partial(), r.check.header
	n, err := r.input.Read(p)
	if good, violation := r.check.scan(p[:n]); violation {
		return good, errWebSocketMaskDirection
	}
	if r.check.partial() && (!wasPartial || r.check.header != previous) {
		if deadlineErr := r.setDeadline(time.Now().Add(r.timeout)); deadlineErr != nil {
			return n, deadlineErr
		}
	} else if wasPartial && !r.check.partial() {
		if deadlineErr := r.setDeadline(time.Time{}); deadlineErr != nil {
			return n, deadlineErr
		}
	}
	return n, webSocketTransportEOF(err)
}

type webSocketUpgradeBody struct {
	io.ReadWriteCloser
	reader webSocketFrameReader
}

func (b *webSocketUpgradeBody) Read(p []byte) (int, error) { return b.reader.Read(p) }

type webSocketMaskCheck struct {
	masked   bool
	first    bool
	extended int
	mask     int
	length   uint64
	header   uint64
	failed   bool
}

func (s *webSocketMaskCheck) partial() bool { return s.first || s.extended != 0 || s.mask != 0 }

func (s *webSocketMaskCheck) scan(p []byte) (int, bool) {
	if s.failed {
		return 0, true
	}
	for i := 0; i < len(p); {
		switch {
		case s.extended != 0:
			s.length = s.length<<8 | uint64(p[i])
			s.extended--
		case s.mask != 0:
			s.mask--
		case s.length != 0:
			n := min(s.length, uint64(len(p)-i))
			i += int(n)
			s.length -= n
			continue
		case !s.first:
			s.first = true
			s.header++
		default:
			s.first = false
			if masked := p[i]&0x80 != 0; masked != s.masked {
				s.failed = true
				return i, true
			}
			if s.masked {
				s.mask = 4
			}
			switch length := p[i] & 0x7f; length {
			case 126:
				s.extended = 2
			case 127:
				s.extended = 8
			default:
				s.length = uint64(length)
			}
		}
		i++
	}
	return len(p), false
}

// A message reader may treat a transport EOF as its own message terminator.
// Translate socket EOF at the wire boundary so incomplete messages fail.
func webSocketTransportEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
