// Package transportreader owns one stream reader's frame boundaries and
// buffer lifetime. Its caller supplies endpoint-specific quota and delivery.
package transportreader

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

const initialStreamReadBytes = 4 << 10

// Options supplies the stream limits and owner operations for a reader.
// Callbacks run synchronously. Reserve returns a nonzero storage token on
// success. The reader reserves a replacement before releasing the old
// charge, and Pinned reports whether a retained frame bars compaction.
// Deliver receives an exact borrowed frame, its storage and the byte count
// still buffered (including this frame). It reports whether scratch can be
// reused. BudgetError is returned when a frame exceeds the entire buffer
// budget. ReportFrameFailure observes invalid framing or that size failure.
type Options[S comparable] struct {
	Framing            sip.Limits
	MaxBufferBytes     int
	FrameTimeout       time.Duration
	BudgetError        error
	Reserve            func(int) (S, error)
	Release            func(S)
	Pinned             func(S) bool
	Deliver            func(frame []byte, scratch *sip.Scratch, storage S, receivedAt time.Time, streamBytes int) (bool, error)
	Activity           func() error
	ReadError          func(error) error
	ReportFrameFailure func(error)
}

type streamInput[S comparable] struct {
	owner   Options[S]
	buffer  []byte
	storage S
	scratch *sip.Scratch
	start   int
	scanner transport.FrameScanner

	messageLimit int
	receivedAt   time.Time
	deadline     time.Time
}

// Read owns stream reads until framing, I/O, or the owner ends the receive
// loop. It releases the reader's last charge before returning.
func Read[S comparable](options Options[S], read func(context.Context, []byte) socket.IOResult) error {
	scanner, err := transport.NewFrameScanner(options.Framing)
	if err != nil {
		return err
	}
	input := streamInput[S]{owner: options, scanner: scanner, messageLimit: scanner.MaxMessageBytes()}
	defer input.dropCharge()
	var readErr error
	for {
		skipped, extent, err := input.scanner.Scan(input.buffer[input.start:])
		input.start += skipped
		if skipped != 0 {
			input.deadline = time.Time{}
		}
		if err != nil {
			options.ReportFrameFailure(err)
			return err
		}
		// A frame larger than the endpoint's entire reader budget cannot
		// complete, even on an otherwise idle endpoint.
		if extent > options.MaxBufferBytes {
			options.ReportFrameFailure(options.BudgetError)
			return options.BudgetError
		}
		pending := input.buffer[input.start:]
		if extent > 0 && len(pending) >= extent {
			reuse, err := options.Deliver(pending[:extent:extent], input.scratch, input.storage, input.receivedAt, len(pending))
			if err != nil {
				return err
			}
			if !reuse {
				input.scratch = new(sip.Scratch)
			}
			input.start += extent
			input.scanner.Reset()
			input.deadline = time.Time{}
			continue
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) && len(pending) != 0 {
				err := transport.IncompleteFrameError{}
				options.ReportFrameFailure(err)
				return err
			}
			return readErr
		}
		if len(pending) != 0 && input.deadline.IsZero() {
			input.deadline = input.receivedAt.Add(options.FrameTimeout)
		}
		if !input.deadline.IsZero() && time.Until(input.deadline) <= 0 {
			return context.DeadlineExceeded
		}
		if err := input.makeReadSpace(extent); err != nil {
			return err
		}
		n, err := input.read(read)
		if n != 0 {
			if activityErr := options.Activity(); activityErr != nil {
				return activityErr
			}
		} else if err == nil {
			err = io.ErrNoProgress
		}
		readErr = err
	}
}

func (input *streamInput[S]) makeReadSpace(extent int) error {
	if len(input.buffer) < cap(input.buffer) {
		return nil
	}
	pending := input.buffer[input.start:]
	if input.start != 0 && !input.owner.Pinned(input.storage) {
		copy(input.buffer, pending)
		input.buffer = input.buffer[:len(pending)]
		input.start = 0
		return nil
	}
	size := min(initialStreamReadBytes, input.messageLimit, input.owner.MaxBufferBytes)
	if len(pending) != 0 {
		size = cap(input.buffer)
		if len(pending) == size {
			size += min(size, input.messageLimit-size)
			if extent != 0 {
				size = min(size, extent)
			}
		}
	}
	if size <= len(pending) {
		return &sip.FrameError{Kind: sip.FrameTooLarge}
	}
	storage, err := input.owner.Reserve(size)
	if err != nil {
		return err
	}

	// Charge both allocations across the copy. A retained old segment keeps
	// its independent hold charge after losing the reader's charge.
	buffer := make([]byte, len(pending), size)
	copy(buffer, pending)
	var noStorage S
	if input.storage == noStorage {
		input.scratch = new(sip.Scratch)
	} else {
		// Current scratch is unheld but may still reference the old segment.
		// Held frames already have their own scratch.
		*input.scratch = sip.Scratch{}
	}
	input.buffer = buffer
	input.start = 0
	input.dropCharge()
	input.storage = storage
	return nil
}

func (input *streamInput[S]) dropCharge() {
	var noStorage S
	if input.storage != noStorage {
		input.owner.Release(input.storage)
	}
}

func (input *streamInput[S]) read(read func(context.Context, []byte) socket.IOResult) (int, error) {
	// Native socket closure ends the read. The frame deadline separately
	// covers a partially received message while the socket stays open.
	ctx := context.Background()
	if !input.deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, input.deadline)
		defer cancel()
	}
	oldLength := len(input.buffer)
	dst := input.buffer[oldLength:cap(input.buffer)]
	result := read(ctx, dst)
	if result.Count < 0 || result.Count > len(dst) {
		return 0, errors.New("invalid SIP stream read count")
	}
	if result.Count != 0 {
		input.buffer = input.buffer[:oldLength+result.Count]
		input.receivedAt = time.Now()
	}
	return result.Count, input.owner.ReadError(result.Err)
}
