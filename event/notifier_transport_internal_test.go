package event

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
)

func TestNotifierTransportPendingWrite(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		name := "write completes"
		if canceled {
			name = "write canceled"
		}
		t.Run(name, func(t *testing.T) {
			endpoint, dialog := newNotifierTransportDialog(t)
			peer, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = peer.Close() })
			connected, allowWrite := make(chan struct{}), make(chan struct{})
			releaseWriter := sync.OnceFunc(func() { close(allowWrite) })
			defer releaseWriter()
			if _, err := endpoint.StartTCP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.TCPListenerOptions{
				StateHandler: func(_ *sipforge.Transport, state sipforge.TransportStateEvent) {
					if state == sipforge.TransportStateConnected {
						close(connected)
						<-allowWrite
					}
				},
			}); err != nil {
				t.Fatal(err)
			}
			address := peer.Addr().(*net.TCPAddr).AddrPort()
			transport, err := endpoint.AcquireTCP(address, sipforge.TCPAcquireOptions{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(transport.Release)
			awaitNotifierTransport(t, connected)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := prepareTestNotify(t, dialog)
			retained := out.Retain()
			t.Cleanup(retained.Release)
			written := make(chan bool, 2)
			unexpectedRejection := make(chan error, 1)
			nativeFailure := make(chan error, 1)
			if err := submitNotifierRequest(ctx, out, dialog, NotifySendOptions{Transport: transport, Peer: address}, nil, nil,
				func() { written <- out.Message() == nil },
				func(_ *sipforge.Transaction, event sipforge.TransactionEvent) {
					if event.Kind == sipforge.TransactionTransportFailure && event.State == sipforge.TransactionTerminated {
						nativeFailure <- event.Err
					}
				}, func(err error, _ bool) { unexpectedRejection <- err }); err != nil {
				t.Fatal(err)
			}
			if out.Message() != nil {
				t.Fatal("pending native NOTIFY failed to transfer the submitted reference")
			}
			select {
			case <-written:
				t.Fatal("NOTIFY write callback fired while the stream writer was blocked")
			default:
			}
			if canceled {
				cancel()
				if err := awaitNotifierTransport(t, nativeFailure); !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled NOTIFY callback error = %v", err)
				}
				select {
				case <-written:
					t.Fatal("NOTIFY write callback fired after cancellation")
				default:
				}
			} else {
				releaseWriter()
				if !awaitNotifierTransport(t, written) {
					t.Fatal("NOTIFY write callback observed caller ownership")
				}
				if err := peer.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Fatal(err)
				}
				connection, err := peer.AcceptTCP()
				if err != nil {
					t.Fatal(err)
				}
				defer connection.Close()
				if err := connection.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Fatal(err)
				}
				start, err := bufio.NewReader(connection).ReadString('\n')
				if err != nil || !strings.HasPrefix(start, "NOTIFY sip:") {
					t.Fatalf("peer received %q, %v", start, err)
				}
			}
			if retained.Message() == nil {
				t.Fatal("native NOTIFY released the caller's independent reference")
			}
			select {
			case err := <-unexpectedRejection:
				t.Fatalf("admitted NOTIFY reported pre-admission rejection: %v", err)
			default:
			}
		})
	}
}

func TestNotifierTransportLocationRejectionOwnership(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		name := "inline"
		if deferred {
			name = "deferred"
		}
		t.Run(name, func(t *testing.T) {
			endpoint, dialog := newNotifierTransportDialog(t)
			locationErr := errors.New("test notifier location failed")
			location := make(chan func([]sipforge.LocationCandidate, error), 1)
			if err := endpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, result func([]sipforge.LocationCandidate, error)) {
				if deferred {
					location <- result
				} else {
					result(nil, locationErr)
				}
			}); err != nil {
				t.Fatal(err)
			}
			type failure struct {
				err      error
				accepted bool
			}
			failed := make(chan failure, 2)
			out := prepareTestNotify(t, dialog)
			retained := out.Retain()
			t.Cleanup(retained.Release)
			err := submitNotifierRequest(t.Context(), out, dialog, NotifySendOptions{}, func(*sip.Message) error {
				t.Error("preparation ran after route rejection")
				return nil
			}, nil, nil, nil,
				func(err error, accepted bool) { failed <- failure{err, accepted} })
			if deferred {
				if err != nil || out.Message() != nil {
					t.Fatalf("deferred admission = %v, caller owns request = %t", err, out.Message() != nil)
				}
				awaitNotifierTransport(t, location)(nil, locationErr)
			} else if !errors.Is(err, locationErr) || out.Message() == nil {
				t.Fatalf("inline rejection = %v, caller owns request = %t", err, out.Message() != nil)
			}
			if got := awaitNotifierTransport(t, failed); !errors.Is(got.err, locationErr) || got.accepted != deferred {
				t.Fatalf("failure callback = %+v, want accepted = %t", got, deferred)
			}
			if retained.Message() == nil {
				t.Fatal("location failure released the caller's independent reference")
			}
		})
	}
}

func TestNotifierTransportPreparesAfterDeferredLocation(t *testing.T) {
	prepareErr := errors.New("test notifier preparation failed")
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "writes prepared metadata"},
		{name: "rejects preparation failure", err: prepareErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, dialog := newNotifierTransportDialog(t)
			location := make(chan func([]sipforge.LocationCandidate, error), 1)
			if err := endpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, result func([]sipforge.LocationCandidate, error)) {
				location <- result
			}); err != nil {
				t.Fatal(err)
			}
			prepared := make(chan struct{}, 1)
			written := make(chan struct{}, 1)
			type failure struct {
				err      error
				accepted bool
			}
			failed := make(chan failure, 1)
			out := prepareTestNotify(t, dialog)
			row, _, err := sip.ParseHeaderValue([]byte("Subscription-State"), []byte("active;expires=17"))
			if err != nil {
				t.Fatal(err)
			}
			err = submitNotifierRequest(t.Context(), out, dialog, NotifySendOptions{}, func(message *sip.Message) error {
				prepared <- struct{}{}
				if tc.err != nil {
					return tc.err
				}
				return message.AppendHeader(row)
			}, func(message sipforge.MessageView) error {
				for i := range message.HeaderCount() {
					field, _ := message.HeaderAt(i)
					if value, found := field.SubscriptionState(); found && value.HasExpires && value.Expires == 17 {
						return nil
					}
				}
				return errors.New("native NOTIFY validation did not see prepared expiry")
			}, func() { written <- struct{}{} }, nil,
				func(err error, accepted bool) { failed <- failure{err, accepted} })
			if err != nil || out.Message() != nil {
				t.Fatalf("deferred admission = %v, caller owns request = %t", err, out.Message() != nil)
			}
			select {
			case <-prepared:
				t.Fatal("NOTIFY preparation ran before route resolution")
			default:
			}
			target, err := routing.DestinationForURI(dialog.Info().Target)
			if err != nil {
				t.Fatal(err)
			}
			awaitNotifierTransport(t, location)([]sipforge.LocationCandidate{{
				Address: netip.AddrPortFrom(netip.MustParseAddr(target.Host), target.Port), Transport: sipforge.TransportUDP,
			}}, nil)
			awaitNotifierTransport(t, prepared)
			if tc.err != nil {
				if got := awaitNotifierTransport(t, failed); !errors.Is(got.err, tc.err) || !got.accepted {
					t.Fatalf("deferred preparation failure = %+v", got)
				}
				select {
				case <-written:
					t.Fatal("NOTIFY was written despite preparation failure")
				default:
				}
				return
			}
			select {
			case <-written:
			case got := <-failed:
				t.Fatalf("prepared NOTIFY submission failed: %v", got.err)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for prepared NOTIFY write")
			}
		})
	}
}

func newNotifierTransportDialog(t *testing.T) (*sipforge.Endpoint, *sipforge.Dialog) {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	udp, err := endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(udp.Release)
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	type result struct {
		dialog *sipforge.Dialog
		err    error
	}
	created := make(chan result, 1)
	ctx := t.Context()
	if _, err := endpoint.RegisterModule(sipforge.Module{Name: "test-notifier-transport-early-dialog",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodInvite {
				return false
			}
			dialog, err := makeNotifierTransportEarlyDialog(ctx, endpoint, in)
			created <- result{dialog, err}
			return true
		},
	}); err != nil {
		t.Fatal(err)
	}
	request := fmt.Appendf(nil, "INVITE sip:notifier@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-transport;rport\r\n"+
		"From: <sip:remote@example.test>;tag=outside\r\nTo: <sip:notifier@example.test>\r\n"+
		"Call-ID: notifier-transport@example.test\r\nCSeq: 41 INVITE\r\nContact: <sip:remote@%s>\r\n"+
		"Max-Forwards: 70\r\nContent-Length: 0\r\n\r\n", udp.LocalAddr(), peer.LocalAddr(), peer.LocalAddr())
	if _, err := peer.WriteToUDPAddrPort(request, udp.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	res := awaitNotifierTransport(t, created)
	if res.err != nil {
		t.Fatal(res.err)
	}
	t.Cleanup(res.dialog.Release)
	return endpoint, res.dialog
}

func makeNotifierTransportEarlyDialog(ctx context.Context, endpoint *sipforge.Endpoint, in *sipforge.ReceiveContext) (*sipforge.Dialog, error) {
	tx, err := endpoint.NewInviteServerTransaction(in, sipforge.InviteServerOptions{}, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Release()
	dialog, err := endpoint.NewServerDialog(in, tx, sipforge.ServerDialogOptions{})
	if err != nil {
		return nil, err
	}
	if err := tx.FeedRequest(in); err != nil {
		dialog.Release()
		return nil, err
	}
	response, err := dialog.PrepareInviteResponse(in, 180, "")
	if err != nil {
		dialog.Release()
		return nil, err
	}
	result, _, err := tx.SendInviteResponse(ctx, response)
	if err != nil {
		response.Release()
		dialog.Release()
		return nil, err
	}
	if result.Err != nil {
		dialog.Release()
		return nil, result.Err
	}
	return dialog, nil
}

func prepareTestNotify(t *testing.T, dialog *sipforge.Dialog) *sipforge.SendContext {
	t.Helper()
	method, _ := sip.BorrowMethod([]byte("NOTIFY"))
	out, err := dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	return out
}

func awaitNotifierTransport[T any](t *testing.T, got <-chan T) T {
	t.Helper()
	select {
	case value := <-got:
		return value
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for notifier transport")
		var zero T
		return zero
	}
}
