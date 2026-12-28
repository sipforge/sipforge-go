package registration

import (
	"errors"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRegistrationTransportSwitchesSourceAndLimitsViaOverride(t *testing.T) {
	f := registrationTestRetryFixture(t)
	a := f.transport
	b := startEndpointUDPTest(t, f.endpoint, udpEndpointTestBind,
		sipforge.UDPOptions{Published: sipforge.PublishedAddress{Host: "second-registration.example.test", Port: 5091}})
	options := registrationTestOptions(t, registrationTestTarget)
	client := registrationTestNew(t, f.endpoint, options)
	if report, ok := client.LastTransport(); ok || report != (TransportSnapshot{}) {
		t.Fatalf("initial last transport = %+v, present %t", report, ok)
	}
	overrideHost := []byte("registration-via.example.test")
	override := sipforge.PublishedAddress{Host: string(overrideHost), Port: 5099}
	held := a.Retain()
	if held == nil {
		t.Fatal("could not retain first UDP transport")
	}
	setErr := errors.Join(client.SetUDPTransport(held), client.SetViaSentBy(held, override))
	held.Release()
	if setErr != nil {
		t.Fatal(setErr)
	}
	clear(overrideHost)
	var previous registrationWireRequest
	var contacts []registrationTestBinding
	var reportA, reportB TransportSnapshot
	for _, step := range []struct {
		name        string
		source      *sipforge.Transport
		explicit    *sipforge.Transport
		bind        *sipforge.Transport
		expectedVia sipforge.PublishedAddress
		clear       bool
	}{
		{name: "bound first socket", source: a, expectedVia: override},
		{name: "per-send second socket", source: b, explicit: b, expectedVia: b.PublishedAddr()},
		{name: "bound second socket", source: b, bind: b, expectedVia: b.PublishedAddr()},
		{name: "return to first socket and clear override", source: a, bind: a, expectedVia: a.PublishedAddr(), clear: true},
	} {
		if step.bind != nil {
			if err := client.SetUDPTransport(step.bind); err != nil {
				t.Fatal(err)
			}
		}
		if step.clear {
			if err := client.SetViaSentBy(nil, sipforge.PublishedAddress{}); err != nil {
				t.Fatal(err)
			}
		}
		f.transport = step.source
		send, events := registrationTestCompletion(t)
		send.Transport = step.explicit
		registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
		request := registrationTestRead(t, f)
		statelessWireVia(t, request.wire, "UDP", step.expectedVia.Host, step.expectedVia.Port, sip.ViaRPortBare)
		gotContacts := registrationTestBindings(t, request.message)
		if previous.message != nil {
			registrationTestNewAttempt(t, previous, request)
			if !slices.Equal(gotContacts, contacts) {
				t.Fatalf("%s changed Contact: %+v, want %+v", step.name, gotContacts, contacts)
			}
		} else if len(gotContacts) != 1 || gotContacts[0].target != "sip:device@192.0.2.10" ||
			gotContacts[0].expires != (Expiry{Seconds: 30, Present: true}) || !gotContacts[0].qPresent || gotContacts[0].q != 700 {
			t.Fatalf("initial configured Contact = %+v", gotContacts)
		}
		previous, contacts = request, gotContacts
		registrationTestReply(t, f, request, 200, "OK", "")
		if completion := endpointAwait(t, events); completion.result.Code != 200 || completion.result.Err != nil {
			t.Fatalf("%s completion = %+v", step.name, completion)
		}
		report, ok := client.LastTransport()
		if !ok || report.ID == 0 || report.Info.Type != sipforge.TransportUDP ||
			report.Local != step.source.LocalAddr() || report.Published != step.source.PublishedAddr() {
			t.Fatalf("%s last transport = %+v, present %t", step.name, report, ok)
		}
		if step.source == a {
			if reportA.ID != 0 && reportA != report {
				t.Fatalf("report for first socket changed after reselection: %+v, want %+v", report, reportA)
			}
			reportA = report
		} else {
			if reportB.ID != 0 && reportB != report {
				t.Fatalf("report for second socket changed after reselection: %+v, want %+v", report, reportB)
			}
			reportB = report
		}
	}
	if reportA.ID == reportB.ID {
		t.Fatalf("two live sockets have same reported identity: %+v and %+v", reportA, reportB)
	}
	client.ReleaseLastTransport()
	client.ReleaseLastTransport()
	if current, ok := client.LastTransport(); ok || current != (TransportSnapshot{}) || reportA.Local != a.LocalAddr() {
		t.Fatalf("release retained a report or invalidated copied value: current %+v, present %t, copy %+v", current, ok, reportA)
	}
}

func TestRegistrationTransportReportHoldsExactlyOneIndependentReference(t *testing.T) {
	// Compare copies of the reference ledger after endpoint shutdown removes
	// the service's own holds. Registration's copied report remains owned by
	// the client until explicitly released or the client is destroyed.
	measure := func(t *testing.T, releases int) int {
		t.Helper()
		reports := make(chan sipforge.ReferenceReport, 1)
		endpoint := newEndpointTest(t, sipforge.Config{
			EnableTransactions: true,
			ReferenceDiagnostics: &sipforge.ReferenceDiagnosticsOptions{
				MaxEntries: 64,
				Report:     func(report sipforge.ReferenceReport) { reports <- report },
			},
		})
		t.Cleanup(func() { _ = endpoint.Close() })
		f := statefulRequestFixture{
			endpoint:  endpoint,
			transport: startEndpointUDPTest(t, endpoint, udpEndpointTestBind, sipforge.UDPOptions{}),
			first:     udpEndpointTestSocket(t, "udp4", udpEndpointTestBind),
		}
		options := registrationTestOptions(t, "sip:"+udpEndpointTestAddr(f.first).String())
		client := registrationTestNew(t, endpoint, options)
		type releaseObservation struct {
			result  Result
			report  TransportSnapshot
			existed bool
			remains bool
		}
		observed := make(chan releaseObservation, 1)
		send := SendOptions{StatelessOptions: sipforge.StatelessOptions{Transport: f.transport}}
		send.OnComplete = func(client *Client, result Result) {
			result.Response = nil
			snapshot, existed := client.LastTransport()
			for range releases {
				client.ReleaseLastTransport()
			}
			_, remains := client.LastTransport()
			observed <- releaseObservation{result: result, report: snapshot, existed: existed, remains: remains}
		}
		registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
		request := registrationTestRead(t, f)
		registrationTestReply(t, f, request, 200, "OK", "")
		got := endpointAwait(t, observed)
		if got.result.Code != 200 || got.result.Err != nil || !got.existed ||
			got.remains != (releases == 0) || got.report.Local != f.transport.LocalAddr() {
			t.Fatalf("last transport release after %d calls = %+v", releases, got)
		}
		if err := endpoint.Close(); err != nil {
			t.Fatal(err)
		}
		audit := endpointAwait(t, reports)
		if audit.Omitted != 0 {
			t.Fatalf("reference report omitted %d entries", audit.Omitted)
		}
		count := 0
		for _, reference := range audit.References {
			if reference.Kind == "transport" && reference.Generation == got.report.ID {
				count++
			}
		}
		return count
	}
	before, released, repeated := measure(t, 0), measure(t, 1), measure(t, 2)
	if before-released != 1 || released != repeated {
		t.Fatalf("last transport references before, released, repeated = %d, %d, %d", before, released, repeated)
	}
}

func TestRegistrationTransportViaOverrideTracksRetainedSocket(t *testing.T) {
	f := registrationTestRetryFixture(t)
	client := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
	override := sipforge.PublishedAddress{Host: "retained-registration.example.test", Port: 5099}
	if err := errors.Join(client.SetUDPTransport(f.transport), client.SetViaSentBy(f.transport, override)); err != nil {
		t.Fatal(err)
	}
	if err := f.transport.PauseUDP(sipforge.UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	if err := f.transport.RestartUDP(sipforge.UDPRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	send, events := registrationTestCompletion(t)
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	first := registrationTestRead(t, f)
	statelessWireVia(t, first.wire, "UDP", override.Host, override.Port, sip.ViaRPortBare)
	registrationTestReply(t, f, first, 200, "OK", "")
	if completion := endpointAwait(t, events); completion.result.Code != 200 || completion.result.Err != nil {
		t.Fatalf("retained-socket completion = %+v", completion)
	}

	replacement := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	if err := f.transport.PauseUDP(sipforge.UDPPauseCloseSocket); err != nil {
		t.Fatal(err)
	}
	if err := f.transport.RestartUDP(sipforge.UDPRestartOptions{Socket: replacement}); err != nil {
		t.Fatal(err)
	}
	if err := client.SetUDPTransport(f.transport); err != nil {
		t.Fatal(err)
	}
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	second := registrationTestRead(t, f)
	registrationTestNewAttempt(t, first, second)
	publication := f.transport.PublishedAddr()
	statelessWireVia(t, second.wire, "UDP", publication.Host, publication.Port, sip.ViaRPortBare)
	registrationTestReply(t, f, second, 200, "OK", "")
	if completion := endpointAwait(t, events); completion.result.Code != 200 || completion.result.Err != nil {
		t.Fatalf("replacement-socket completion = %+v", completion)
	}
}
