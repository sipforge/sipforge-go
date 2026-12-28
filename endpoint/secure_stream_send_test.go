package endpoint

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
)

// gatedSecureWriter holds a write until the test releases it or cancels an
// attempted record. The endpoint still owns admission and the writer lane.
type gatedSecureWriter struct {
	calls     chan []byte
	release   chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
	recordErr error
}

func (w *gatedSecureWriter) ReadStream(context.Context, []byte) socket.IOResult {
	return socket.IOResult{Err: net.ErrClosed}
}

func (w *gatedSecureWriter) WriteStream(ctx context.Context, payload []byte) socket.IOResult {
	w.calls <- bytes.Clone(payload)
	select {
	case <-w.release:
		return socket.IOResult{Count: len(payload)}
	case <-w.closed:
		return socket.IOResult{Err: net.ErrClosed}
	case <-ctx.Done():
		return socket.IOResult{Err: errors.Join(context.Cause(ctx), net.ErrClosed, w.recordErr)}
	}
}

func (w *gatedSecureWriter) Close() error {
	w.closeOnce.Do(func() { close(w.closed) })
	return nil
}

func TestEndpointTLSSendSerializesInlineAndQueuedWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
	}{
		{name: "queued write follows inline write"},
		{name: "failed record retires stream at zero plaintext bytes", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEndpointTest(t, Config{})
				defer e.Close()
				writer := &gatedSecureWriter{
					calls: make(chan []byte, 3), release: make(chan struct{}), closed: make(chan struct{}),
					recordErr: errors.New("test TLS record write failed"),
				}
				var shutdown atomic.Bool
				state := &transportState{
					endpoint: e, info: TransportTLS.Info(),
					handler: func(_ *Transport, event TransportStateEvent) {
						if event == TransportStateShutdown {
							shutdown.Store(true)
						}
					},
					stream: &streamState{
						StreamLifecycle: connectedTestStream(netip.MustParseAddrPort("127.0.0.1:5061"), StreamOutbound),
						backend:         writer, terminalDone: make(chan struct{}),

						options: TCPListenerOptions{WriteTimeout: 10 * time.Second},
					},
				}
				e.mu.Lock()
				e.publishTransportLocked(state)

				tr := state.retainTransportLocked()
				state.startStreamWorkerLocked("stream writer", state.runStreamSends)
				e.mu.Unlock()
				defer tr.Release()
				first := preparedEndpointTLS(t, e, "first-inline")
				second := preparedEndpointTLS(t, e, "second-queued")
				firstWire, secondWire := encodePrepared(t, first.Message()), encodePrepared(t, second.Message())
				type admission struct {
					result  TransportSendResult
					pending bool
					err     error
				}
				type completion struct {
					result        TransportSendResult
					afterShutdown bool
				}
				inlineResults := make(chan admission, 1)
				inlineCallbacks := make(chan TransportSendResult, 2)
				queuedCallbacks := make(chan completion, 2)
				caller, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				go func() {
					result, pending, err := tr.Send(caller, first, netip.AddrPort{}, func(_ *SendContext, result TransportSendResult) {
						inlineCallbacks <- result
					})
					inlineResults <- admission{result, pending, err}
				}()
				if wire := endpointAwait(t, writer.calls); !bytes.Equal(wire, firstWire) {
					t.Fatalf("inline write = %q; want %q", wire, firstWire)
				}
				result, pending, err := tr.Send(t.Context(), second, netip.AddrPort{}, func(_ *SendContext, result TransportSendResult) {
					queuedCallbacks <- completion{result, shutdown.Load()}
				})
				requireLoopPending(t, result, pending, err)
				if first.Message() != nil || second.Message() != nil {
					t.Fatal("accepted TLS sends did not transfer both references")
				}
				synctest.Wait()
				endpointQuiet(t, writer.calls)
				endpointQuiet(t, queuedCallbacks)
				endpointQuiet(t, inlineResults)

				cause := errors.New("cancel inline TLS send")
				if tc.cancel {
					cancel(cause)
				} else {
					close(writer.release)
				}
				inline := endpointAwait(t, inlineResults)
				queued := endpointAwait(t, queuedCallbacks)
				if inline.pending || inline.err != nil {
					t.Fatalf("first TLS send settled as pending %t, admission error %v", inline.pending, inline.err)
				}
				if tc.cancel {
					if inline.result.Count != 0 || !errors.Is(inline.result.Err, cause) ||
						!errors.Is(inline.result.Err, writer.recordErr) || !errors.Is(inline.result.Err, net.ErrClosed) {
						t.Fatalf("failed inline result = %+v", inline.result)
					}
					if !queued.afterShutdown || queued.result.Count != 0 ||
						!errors.Is(queued.result.Err, cause) || !errors.Is(queued.result.Err, writer.recordErr) {
						t.Fatalf("queued failure = %+v, after shutdown %t", queued.result, queued.afterShutdown)
					}
				} else {
					if inline.result.Count != len(firstWire) || inline.result.Err != nil || queued.afterShutdown ||
						queued.result.Count != len(secondWire) || queued.result.Err != nil {
						t.Fatalf("inline result = %+v, queued result = %+v", inline.result, queued.result)
					}
					if wire := endpointAwait(t, writer.calls); !bytes.Equal(wire, secondWire) {
						t.Fatalf("queued write = %q; want %q", wire, secondWire)
					}
				}
				synctest.Wait()
				endpointQuiet(t, writer.calls)
				endpointQuiet(t, inlineCallbacks)
				endpointQuiet(t, queuedCallbacks)
			})
		})
	}
}
