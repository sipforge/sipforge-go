package performance_test

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/registration"
	"github.com/sipforge/sipforge-go/sip"
)

var populationOutput = flag.String("perf-populations", "", "existing private output directory outside the checkout for population probes")

type populationReport struct {
	Name    string           `json:"name"`
	Samples []resourceSample `json:"samples"`
	Costs   []populationCost `json:"costs"`
}

// TestPerformancePopulations measures allocated but inactive protocol objects,
// open TCP connections and retained receive data. Live call and registration
// occupancy is measured separately by the corresponding traffic workloads.
func TestPerformancePopulations(t *testing.T) {
	if *populationOutput == "" {
		t.Skip("explicit -perf-populations directory required")
	}
	dir, err := privateRunDirectory(*populationOutput)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"transaction", "timer", "dialog", "session", "registration", "connection", "hold", "copy"} {
		t.Run(name, func(t *testing.T) {
			runPopulation(t, dir, name)
		})
	}
	t.Logf("Population results: %s", dir)
}

func runPopulation(t *testing.T, dir, name string) {
	t.Helper()
	count := 32
	limits := sipforge.EndpointLimits{}
	switch name {
	case "timer":
		count = 1024
		limits.PendingTimers = count
	case "transaction", "dialog", "session", "registration":
		count = 256
	case "hold", "copy":
		count = 64
	}
	ep, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true, Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ep.Close(); err != nil {
			t.Error(err)
		}
	})
	releases := make([]func(), 0, count)
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	allocate := populationAllocator(t, ep, name)
	start := time.Now()
	counts := func(n int) map[string]int64 {
		m := map[string]int64{name: int64(n)}
		switch name {
		case "session":
			m["dialog"] = int64(n)
		case "connection":
			m["peer_socket"] = int64(n)
		}
		return m
	}
	idle := collectResources("idle", start, true, counts(0))
	report := populationReport{Name: name, Samples: []resourceSample{idle}}
	for i := range count {
		releases = append(releases, allocate(i))
		if i+1 == count/2 || i+1 == count {
			sample := collectResources("loaded", start, true, counts(i+1))
			cost, err := estimatePopulationCost(name, idle, sample)
			if err != nil {
				t.Fatal(err)
			}
			report.Samples = append(report.Samples, sample)
			report.Costs = append(report.Costs, cost)
		}
	}
	for _, release := range releases {
		release()
	}
	clear(releases)
	releases = releases[:0]
	if err := ep.Close(); err != nil {
		t.Fatal(err)
	}
	report.Samples = append(report.Samples, collectResources("closed", start, true, counts(0)))
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func populationAllocator(t *testing.T, ep *sipforge.Endpoint, name string) func(int) func() {
	t.Helper()
	switch name {
	case "timer":
		return func(_ int) func() {
			cancel, err := ep.After(time.Hour, func() { t.Error("unexpected timer expiry") })
			if err != nil {
				t.Fatal(err)
			}
			return cancel
		}
	case "transaction":
		method, err := sip.NewMethod([]byte("OPTIONS"))
		if err != nil {
			t.Fatal(err)
		}
		return func(i int) func() {
			out, err := ep.NewRequest(sipforge.RequestSpec{Method: method,
				TargetText: []byte("sip:127.0.0.1:5060"), FromText: []byte("<sip:sender@performance.invalid>"),
				ToText: []byte("<sip:peer@performance.invalid>"), CSeq: 1, HasCSeq: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := out.Message().SetTopViaBranch(fmt.Appendf(nil, "z9hG4bK-population-%d", i)); err != nil {
				out.Release()
				t.Fatal(err)
			}
			tx, err := ep.NewClientTransaction(out, nil)
			out.Release()
			if err != nil {
				t.Fatal(err)
			}
			found := ep.FindTransaction(tx.Info().Key)
			if found == nil {
				tx.Release()
				t.Fatal("transaction absent from index")
			}
			found.Release()
			return func() {
				if err := tx.Terminate(487); err != nil {
					t.Error(err)
				}
				tx.Release()
			}
		}
	case "dialog", "session":
		var service *invite.Service
		if name == "session" {
			var err error
			service, err = invite.NewService(ep)
			if err != nil {
				t.Fatal(err)
			}
		}
		return func(_ int) func() {
			dialog, err := ep.NewClientDialog(sipforge.ClientDialogOptions{
				LocalText: []byte("<sip:local@performance.invalid>"), RemoteText: []byte("<sip:peer@performance.invalid>")})
			if err != nil {
				t.Fatal(err)
			}
			if service == nil {
				return dialog.Release
			}
			session, err := service.NewClient(dialog, invite.SessionOptions{})
			if err != nil {
				dialog.Release()
				t.Fatal(err)
			}
			return func() {
				session.Release()
				dialog.Release()
			}
		}
	case "registration":
		return func(i int) func() {
			client, err := registration.NewClient(ep, registration.Options{
				RegistrarText: []byte("sip:127.0.0.1:5060"),
				FromText:      fmt.Appendf(nil, "<sip:user-%d@performance.invalid>", i),
				ToText:        fmt.Appendf(nil, "<sip:user-%d@performance.invalid>", i),
			})
			if err != nil {
				t.Fatal(err)
			}
			return func() {
				if err := client.Destroy(true); err != nil {
					t.Error(err)
				}
			}
		}
	case "connection":
		return connectionPopulation(t, ep)
	case "hold", "copy":
		return framePopulation(t, ep, name)
	default:
		t.Fatalf("unknown population %q", name)
		return nil
	}
}

func connectionPopulation(t *testing.T, ep *sipforge.Endpoint) func(int) func() {
	t.Helper()
	if _, err := ep.StartTCP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.TCPListenerOptions{}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	address := listener.Addr().(*net.TCPAddr).AddrPort()
	return func(_ int) func() {
		flow, err := ep.AcquireTCP(address, sipforge.TCPAcquireOptions{DisableReuse: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := listener.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			flow.Release()
			t.Fatal(err)
		}
		conn, err := listener.AcceptTCP()
		if err != nil {
			flow.Release()
			t.Fatal(err)
		}
		return func() {
			_ = flow.ForceShutdown()
			flow.Release()
			_ = conn.Close()
		}
	}
}

func framePopulation(t *testing.T, ep *sipforge.Endpoint, name string) func(int) func() {
	t.Helper()
	type result struct {
		release func()
		err     error
	}
	received := make(chan result, 1)
	_, err := ep.RegisterModule(sipforge.Module{Name: "population-frame", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		var captured result
		if name == "hold" {
			hold, err := in.HoldFrame()
			captured.err = err
			if err == nil {
				captured.release = hold.Release
			}
		} else {
			copy, err := in.Message().Clone()
			captured.err = err
			if err == nil {
				captured.release = func() {
					if !copy.IsRequest() {
						t.Error("retained copy became invalid")
					}
				}
			}
		}
		select {
		case received <- captured:
		case <-t.Context().Done():
			if captured.release != nil {
				captured.release()
			}
		}
		return true
	}})
	if err != nil {
		t.Fatal(err)
	}
	transport, err := ep.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(transport.LocalAddr()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return func(i int) func() {
		wire := fmt.Appendf(nil, "OPTIONS sip:peer@localhost SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-pop%d\r\nFrom: <sip:sender@localhost>;tag=pop\r\nTo: <sip:peer@localhost>\r\nCall-ID: population-%d\r\nCSeq: 1 OPTIONS\r\nMax-Forwards: 70\r\nContent-Length: 0\r\n\r\n", conn.LocalAddr(), i, i)
		if _, err := conn.Write(wire); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-received:
			if got.err != nil {
				t.Fatal(got.err)
			}
			return got.release
		case <-time.After(2 * time.Second):
			t.Fatal("receive probe timed out")
			return nil
		}
	}
}
