package endpoint

import (
	"bytes"
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestCloneLogicalRequestRestoresStrictRouteOnCopy(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const target = "sip:callee.example.test;transport=udp"
	const strict = "<sip:strict.example.test;transport=udp>"
	const loose = "<sip:loose.example.test;lr>"
	out := routeTestRequest(t, e, target, strict, loose)
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("logical body"))
	if err != nil {
		t.Fatal(err)
	}
	m := out.Message()
	if err := m.SetBody(body); err != nil {
		t.Fatal(err)
	}
	if _, err := out.PrepareRequestRoute(RequestRouteOptions{}); err != nil {
		t.Fatal(err)
	}
	added := preparationHeader(t, "X-Preparation", []byte("preserved"))
	if err := m.AppendHeader(added); err != nil {
		t.Fatal(err)
	}
	prepared := encodePrepared(t, m)
	logical, err := out.CloneLogicalRequest()
	if err != nil {
		t.Fatal(err)
	}
	requireRequestRouteShape(t, logical, target, strict, loose)
	if string(logical.Body().Bytes()) != "logical body" || len(inviteACKValues(logical, "X-Preparation")) != 1 {
		t.Fatal("logical clone lost body or unrelated header")
	}
	if err := logical.SetRequestURI(routeTestURI(t, []byte("sip:other.example.test"))); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encodePrepared(t, m), prepared) {
		t.Fatal("cloning or editing the logical copy changed the source")
	}
	if restored, err := out.RestoreRequestRoute(); err != nil || !restored {
		t.Fatalf("original rewrite was consumed by clone: restored %t, %v", restored, err)
	}
	requireRequestRouteShape(t, m, target, strict, loose)
	if _, err := out.PrepareRequestRoute(RequestRouteOptions{}); err != nil {
		t.Fatal(err)
	}
	index, _, _ := m.FindHeaderByType(sip.HeaderRoute, 0)
	if err := m.ReplaceHeader(index, preparationHeader(t, "Route", []byte("<sip:updated.example.test;lr>"))); err != nil {
		t.Fatal(err)
	}
	changed := encodePrepared(t, m)
	if clone, err := out.CloneLogicalRequest(); clone != nil || !errors.Is(err, ErrRouteChanged) {
		t.Fatalf("stale route clone = %p, %v", clone, err)
	}
	if !bytes.Equal(encodePrepared(t, m), changed) {
		t.Fatal("failed logical clone changed the edited source")
	}
}

func TestDialogRedirectInviteGuardsPreparedRoutingAgainstHooks(t *testing.T) {
	for _, test := range []struct {
		name, route string
		mutate      bool
		want        error
	}{
		{name: "request target", route: "<sip:strict.example.test>", mutate: true, want: ErrRouteChanged},
		{name: "From", route: "<sip:strict.example.test>", mutate: true, want: ErrInvalidDialog},
		{name: "To", route: "<sip:strict.example.test>", mutate: true, want: ErrInvalidDialog},
		{name: "hidden Route", route: "<sip:proxy.example.test;lr;hide>", mutate: true, want: ErrRouteChanged},
		{name: "native strict", route: "<sip:strict.example.test>"},
		{name: "native hidden", route: "<sip:proxy.example.test;lr;hide>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, false)
			d := createClientIdentityDialog(t, e, ClientDialogOptions{
				LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:called@example.test>"),
			})
			if err := d.SetInitialRoutes(preparationHeader(t, "Route", []byte(test.route))); err != nil {
				t.Fatal(err)
			}
			original, err := d.PrepareInvite()
			if err != nil {
				t.Fatal(err)
			}
			defer original.Release()
			candidate := routeTestURI(t, []byte("sip:chosen@example.test"))
			next, out, err := d.PrepareRedirectInvite(original.Message(), candidate, false)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			defer releaseUnsentDialogUsageDraft(out)
			if _, err := out.PrepareRequestRoute(RequestRouteOptions{EnableHiddenRoutes: test.name == "native hidden"}); err != nil {
				t.Fatal(err)
			}
			if test.mutate {
				var change func(*sip.Message) error
				switch test.name {
				case "request target":
					target := routeTestURI(t, []byte("sip:changed.example.test"))
					change = func(m *sip.Message) error { return m.SetRequestURI(target) }
				case "From", "To":
					kind, value := sip.HeaderTo, "<sip:changed@example.test>"
					if test.name == "From" {
						kind, value = sip.HeaderFrom, value+";tag="+d.Info().Key.LocalTag
					}
					row := preparationHeader(t, test.name, []byte(value))
					change = func(m *sip.Message) error {
						index, _, _ := m.FindHeaderByType(kind, 0)
						return m.ReplaceHeader(index, row)
					}
				case "hidden Route":
					change = (*sip.Message).HideFirstRoute
				}
				registerEndpointDispatchTest(t, e, Module{
					Name: "redirect-envelope-edit",
					TransmitRequest: func(out *SendContext) error {
						return change(out.Message())
					},
				})
			}
			tx, err := next.NewInviteTransaction(out, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Release()
			result, pending, err := tx.SendInvite(t.Context(), out, peer.transport, peer.address, InviteClientOptions{EnableHiddenRoutes: test.name == "native hidden"})
			if test.want != nil {
				if !errors.Is(err, test.want) || pending || out.Message() == nil || tx.Info().State != TransactionNull {
					t.Fatalf("mutated redirect send = %+v, pending %t, %v, owned %t, tx state %v", result, pending, err, out.Message() != nil, tx.Info().State)
				}
				peer.requireQuiet()
				return
			}
			if err != nil || pending || result.Err != nil || out.Message() != nil {
				t.Fatalf("native redirect send = %+v, pending %t, %v, owned %t", result, pending, err, out.Message() != nil)
			}
			message := parseInviteACKFixture(t, peer.read())
			if test.name == "native strict" {
				requireRequestRouteShape(t, message, "sip:strict.example.test", "<sip:chosen@example.test>")
			} else {
				requireRequestRouteShape(t, message, "sip:chosen@example.test")
			}
		})
	}
}
