package endpoint

import (
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestEndpointAfterCancellationAndCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{EnableTransactions: true, Limits: EndpointLimits{PendingTimers: 1}})
		defer e.Close()
		fired := make(chan string, 2)
		cancel, err := e.After(time.Hour, func() { fired <- "canceled callback" })
		if err != nil {
			t.Fatal(err)
		}
		if next, err := e.After(0, func() {}); next != nil || !errors.Is(err, ErrEndpointCapacity) {
			t.Fatalf("schedule with full endpoint = %v, want capacity error", err)
		}
		dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
			LocalText: []byte("<sip:sender@example.test>"), RemoteText: []byte("<sip:peer@example.test>"),
		})
		if next, err := dialog.After(0, func() {}); next != nil || !errors.Is(err, ErrEndpointCapacity) {
			t.Fatalf("dialog callback with full endpoint = %v, want shared capacity error", err)
		}

		var callers sync.WaitGroup
		callers.Go(cancel)
		callers.Go(cancel)
		callers.Wait()
		cancel()

		if _, err := e.After(time.Second, func() { fired <- "replacement callback" }); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := statelessInlineValue(t, fired); got != "replacement callback" {
			t.Fatalf("fired callback = %q", got)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		endpointQuiet(t, fired)
	})
}

func TestEndpointAfterZeroAndNestedScheduling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{Limits: EndpointLimits{TimerWorkers: 1, PendingTimers: 1}})
		defer e.Close()
		fired := make(chan string, 2)
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		nested := make(chan error, 1)
		cancel, err := e.After(0, func() {
			fired <- "first"
			<-release
			_, err := e.After(0, func() { fired <- "nested" })
			nested <- err
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := endpointAwait(t, fired); got != "first" {
			t.Fatalf("first callback = %q", got)
		}
		cancel()
		unblock()
		if err := endpointAwait(t, nested); err != nil {
			t.Fatal(err)
		}
		if got := endpointAwait(t, fired); got != "nested" {
			t.Fatalf("nested callback = %q", got)
		}
		synctest.Wait()
		endpointQuiet(t, fired)
	})
}

func TestEndpointAfterCloseJoinsRunningAndDiscardsPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{Limits: EndpointLimits{TimerWorkers: 1, PendingTimers: 2}})
		defer e.Close()
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		running, err := e.After(0, func() {
			entered <- struct{}{}
			<-release
		})
		if err != nil {
			t.Fatal(err)
		}
		endpointAwait(t, entered)
		fired := make(chan struct{}, 1)
		pending, err := e.After(time.Second, func() { fired <- struct{}{} })
		if err != nil {
			t.Fatal(err)
		}
		closed := make(chan error, 1)
		go func() { closed <- e.Close() }()
		synctest.Wait()
		endpointQuiet(t, closed)
		if next, err := e.After(0, func() {}); next != nil || !errors.Is(err, ErrEndpointClosed) {
			t.Fatalf("schedule while closing = %v, want endpoint closed", err)
		}
		running()
		time.Sleep(time.Second)
		synctest.Wait()
		endpointQuiet(t, fired)

		unblock()
		if err := endpointAwait(t, closed); err != nil {
			t.Fatal(err)
		}
		pending()
		pending()
		if next, err := e.After(0, func() {}); next != nil || !errors.Is(err, ErrEndpointClosed) {
			t.Fatalf("schedule after close = %v, want endpoint closed", err)
		}
		endpointQuiet(t, fired)
	})
}

func TestEndpointAfterRejectsInvalidInput(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	for _, tt := range []struct {
		delay time.Duration
		run   func()
	}{{delay: -time.Second, run: func() {}}, {delay: 0}} {
		if cancel, err := e.After(tt.delay, tt.run); cancel != nil || err == nil {
			t.Fatalf("After accepted invalid input with delay %v", tt.delay)
		}
	}
	var missing *Endpoint
	if cancel, err := missing.After(0, func() {}); cancel != nil || !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("schedule on nil endpoint = %v, want endpoint closed", err)
	}
}

func TestDialogAfterCancellationAndCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{
			EnableTransactions: true,
			Limits:             EndpointLimits{PendingTimers: 1, TimerWorkers: 1},
		})
		defer e.Close()
		d, err := e.NewClientDialog(ClientDialogOptions{
			LocalText:  []byte("<sip:caller@example.test>"),
			RemoteText: []byte("<sip:callee@example.test>"),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Release()
		fired := make(chan struct{}, 2)
		cancel, err := d.After(time.Hour, func() { fired <- struct{}{} })
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.After(0, func() {}); !errors.Is(err, ErrEndpointCapacity) {
			t.Fatalf("second callback error = %v, want capacity error", err)
		}
		cancel()
		cancel()
		if _, err := d.After(time.Second, func() { fired <- struct{}{} }); err != nil {
			t.Fatal(err)
		}
		d.Release()
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case <-fired:
		default:
			t.Fatal("released handle suppressed its scheduled callback")
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		select {
		case <-fired:
			t.Fatal("canceled callback fired")
		default:
		}
	})
}
