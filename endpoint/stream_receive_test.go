package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	framehold "github.com/sipforge/sipforge-go/internal/frame"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportreader"
	"github.com/sipforge/sipforge-go/sip"
)

func testStreamReaderOptions(t *testing.T, e *Endpoint, messageLimit int) transportreader.Options[*framehold.Storage] {
	return transportreader.Options[*framehold.Storage]{
		Framing:        sip.Limits{MaxHeaderBytes: messageLimit, MaxMessageBytes: messageLimit},
		MaxBufferBytes: e.limits.StreamReadBytes,
		FrameTimeout:   time.Minute,
		BudgetError:    ErrEndpointCapacity,
		Reserve:        e.reserveStreamStorage,
		Release:        e.releaseStreamStorage,
		Pinned:         (*framehold.Storage).Pinned,
		Activity:       func() error { return nil },
		ReadError:      streamIOError,
		ReportFrameFailure: func(err error) {
			t.Fatalf("unexpected frame rejection: %v", err)
		},
	}
}

func TestStreamInputGrowthChargesExactExtentBeforeCopy(t *testing.T) {
	const initial, extent = 4 << 10, (4 << 10) + 84
	const header = "OPTIONS sip:large@example.test SIP/2.0\r\nContent-Length: "
	const digits = 4
	bodyLen := extent - len(header) - digits - len("\r\n\r\n")
	wire := fmt.Appendf(nil, "%s%d\r\n\r\n", header, bodyLen)
	wire = append(wire, bytes.Repeat([]byte{0x5a}, bodyLen)...)
	if len(wire) != extent {
		t.Fatalf("fixture size = %d, want %d", len(wire), extent)
	}

	for _, tc := range []struct {
		name   string
		budget int
		fits   bool
	}{
		{"exact overlap budget", initial + extent, true},
		{"one byte short of overlap budget", initial + extent - 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &Endpoint{limits: EndpointLimits{StreamReadBytes: tc.budget}}
			options := testStreamReaderOptions(t, e, 4*initial)
			var reserves, releases []int
			options.Reserve = func(size int) (*framehold.Storage, error) {
				reserves = append(reserves, size)
				storage, err := e.reserveStreamStorage(size)
				if size == extent {
					want := initial
					if tc.fits {
						want += extent
					}
					if e.streamReadBytes != want {
						t.Fatalf("resize charge before releasing old buffer = %d, want %d", e.streamReadBytes, want)
					}
				}
				return storage, err
			}
			options.Release = func(storage *framehold.Storage) {
				releases = append(releases, storage.Capacity())
				e.releaseStreamStorage(storage)
			}
			delivered := false
			options.Deliver = func(frame []byte, _ *sip.Scratch, storage *framehold.Storage, _ time.Time, buffered int) (bool, error) {
				delivered = true
				if !bytes.Equal(frame, wire) || cap(frame) != extent || buffered != extent ||
					storage.Capacity() != extent || e.streamReadBytes != extent {
					t.Fatalf("grown frame has %d bytes, extent %d, buffer %d, storage %d, reader charge %d",
						len(frame), cap(frame), buffered, storage.Capacity(), e.streamReadBytes)
				}
				return true, nil
			}
			var reads int
			var firstBlock []byte
			err := transportreader.Read(options, func(_ context.Context, dst []byte) socket.IOResult {
				reads++
				switch reads {
				case 1:
					if len(dst) != initial {
						t.Fatalf("first read capacity = %d, want %d", len(dst), initial)
					}
					firstBlock = dst
					return socket.IOResult{Count: copy(dst, wire[:initial])}
				case 2:
					if len(dst) != extent-initial {
						t.Fatalf("second read capacity = %d, want %d", len(dst), extent-initial)
					}
					return socket.IOResult{Count: copy(dst, wire[initial:]), Err: io.EOF}
				default:
					t.Fatalf("unexpected read %d", reads)
					return socket.IOResult{}
				}
			})
			if !slices.Equal(reserves, []int{initial, extent}) || !bytes.Equal(firstBlock, wire[:initial]) {
				t.Fatalf("reserve sizes %v and old pending bytes changed %v", reserves, !bytes.Equal(firstBlock, wire[:initial]))
			}
			if tc.fits {
				if !errors.Is(err, io.EOF) || reads != 2 || !delivered || !slices.Equal(releases, []int{initial, extent}) {
					t.Fatalf("grown reader: err %v, reads %d, delivery %v, released %v", err, reads, delivered, releases)
				}
			} else if !errors.Is(err, ErrEndpointCapacity) || reads != 1 || delivered || !slices.Equal(releases, []int{initial}) {
				t.Fatalf("rejected growth: err %v, reads %d, delivery %v, released %v", err, reads, delivered, releases)
			}
			if e.streamReadBytes != 0 {
				t.Fatalf("reader retirement left %d bytes charged", e.streamReadBytes)
			}
		})
	}
}

func TestStreamInputReplacementClearsUnheldScratch(t *testing.T) {
	const initial = 4 << 10
	const first = "OPTIONS sip:first@example.test SIP/2.0\r\nContent-Length: 0\r\n\r\n"
	const second = "OPTIONS sip:second@example.test SIP/2.0\r\nContent-Length: 0\r\n\r\n"
	const thirdHead = "OPTIONS sip:third@example.test SIP/2.0\r\nX-Test: "
	const thirdEnd = "\r\nContent-Length: 0\r\n\r\n"
	e := &Endpoint{
		limits: EndpointLimits{StreamReadBytes: 2 * initial}, frameQuota: framehold.NewQuota(1, initial, nil),
	}
	options := testStreamReaderOptions(t, e, 2*initial)
	var parser sip.Parser
	var held *FrameRef
	defer func() {
		if held != nil {
			held.Release()
		}
	}()
	var unheld *sip.Message
	var firstStorage *framehold.Storage
	padding := bytes.Repeat([]byte{'x'}, initial-len(first)-len(second)-len(thirdHead))
	thirdPrefix := append([]byte(thirdHead), padding...)
	third := append(bytes.Clone(thirdPrefix), thirdEnd...)

	var delivered int
	options.Deliver = func(frame []byte, scratch *sip.Scratch, storage *framehold.Storage, _ time.Time, _ int) (bool, error) {
		delivered++
		message, err := parser.ParseReadOnly(frame, scratch)
		if err != nil {
			t.Fatal(err)
		}
		switch delivered {
		case 1:
			if string(frame) != first {
				t.Fatal("incorrect first frame")
			}
			firstStorage = storage
			backing := storage.Borrow(message, frame)
			ref, err := backing.Retain()
			held = (*FrameRef)(ref)
			if err != nil {
				t.Fatal(err)
			}
			if backing.EndBorrow() {
				t.Fatal("held frame scratch can be reused")
			}
			return false, nil
		case 2:
			if string(frame) != second || storage != firstStorage || !message.IsRequest() || message.HeaderCount() != 1 {
				t.Fatal("second frame did not populate reader scratch in the first segment")
			}
			unheld = message
		case 3:
			if !bytes.Equal(frame, third) || storage == firstStorage {
				t.Fatal("pinned segment replacement changed or reused the pending frame")
			}
		default:
			t.Fatalf("unexpected frame %d", delivered)
		}
		return true, nil
	}

	var reads int
	err := transportreader.Read(options, func(_ context.Context, dst []byte) socket.IOResult {
		reads++
		switch reads {
		case 1:
			n := copy(dst, first)
			n += copy(dst[n:], second)
			n += copy(dst[n:], thirdPrefix)
			return socket.IOResult{Count: n}
		case 2:
			if unheld == nil || unheld.IsRequest() || unheld.RequestURI() != nil || unheld.HeaderCount() != 0 {
				t.Fatal("unheld scratch still references parsed data from the old segment")
			}
			charged, _ := e.frameQuota.Usage()
			if len(dst) != initial-len(thirdPrefix) || e.streamReadBytes != initial || charged != initial {
				t.Fatalf("replacement read space %d, reader charge %d, hold charge %d", len(dst), e.streamReadBytes, charged)
			}
			return socket.IOResult{Count: copy(dst, thirdEnd), Err: io.EOF}
		default:
			t.Fatalf("unexpected read %d", reads)
			return socket.IOResult{}
		}
	})
	if !errors.Is(err, io.EOF) || reads != 2 || delivered != 3 || e.streamReadBytes != 0 {
		t.Fatalf("reader result %v, %d reads, %d frames, %d bytes charged", err, reads, delivered, e.streamReadBytes)
	}
	if held == nil || string(held.FrameBytes()) != first || !held.Message().IsRequest() || held.Message().HeaderCount() != 1 {
		t.Fatal("replacement changed the held frame")
	}
}

func TestEndpointTCPReadRawCapacity(t *testing.T) {
	// The listener holds the sole socket operation for its accept chain.
	e := newEndpointTest(t, Config{Limits: EndpointLimits{SocketOperations: 1}})
	defer e.Close()
	states := make(chan tcpStateObservation, 8)
	listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(states)})
	raw := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
	connected := requireTCPState(t, states, TransportStateConnected, StreamInbound)
	disconnected := requireTCPState(t, states, TransportStateDisconnected, StreamInbound)
	if disconnected.transport != connected.transport || !errors.Is(disconnected.info.Err, ErrEndpointCapacity) ||
		!errors.Is(disconnected.info.Err, socket.ErrIOCapacity) {
		t.Fatalf("TCP read admission closed %p with %v; want %p and both capacity causes",
			disconnected.transport, disconnected.info.Err, connected.transport)
	}
	requireEndpointTCPClosed(t, raw)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	charged := e.streamReadBytes
	e.mu.Unlock()
	if charged != 0 {
		t.Fatalf("reader retirement left %d bytes charged", charged)
	}
}
