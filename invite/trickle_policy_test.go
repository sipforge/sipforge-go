package invite_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const trickleICEOption = "trickle-ice"

func requireTrickleRows(t *testing.T, message sessionHeaders, rows ...string) {
	t.Helper()
	var actual []string
	for start := 0; ; {
		index, header, found := message.FindHeaderByName([]byte("Recv-Info"), nil, start)
		if !found {
			break
		}
		actual = append(actual, string(header.Value()))
		start = index + 1
	}
	if !slices.Equal(actual, rows) {
		t.Fatalf("Recv-Info rows = %#v, want %#v", actual, rows)
	}
}

func requireTrickleSet(t *testing.T, actual invite.InfoPackageSet, present bool, packages ...string) {
	t.Helper()
	got := slices.Clone(actual.Packages)
	want := slices.Clone(packages)
	slices.Sort(got)
	slices.Sort(want)
	if actual.Present != present || !slices.Equal(got, want) {
		t.Fatalf("Recv-Info set = %+v, want present=%t packages=%q", actual, present, want)
	}
}

func TestTricklePolicySeparatesSessionEndpointAndReceiveWillingness(t *testing.T) {
	for _, tc := range []struct {
		name       string
		policy     invite.TrickleICEPolicy
		advertise  bool
		willing    []string
		rows       []string
		wantOption bool
	}{
		{name: "ordinary"},
		{name: "local support only", policy: invite.TrickleICESupported},
		{name: "explicit empty", policy: invite.TrickleICESupported, willing: []string{}, rows: []string{""}},
		{name: "named willingness independent", willing: []string{trickleICEOption}, rows: []string{trickleICEOption}},
		{name: "endpoint advertisement", advertise: true, wantOption: true},
		{name: "required session", policy: invite.TrickleICERequired, wantOption: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
			transport, peer := sessionUDP(t, endpoint)
			if tc.advertise {
				for range 2 {
					if err := service.AdvertiseTrickleICE(); err != nil {
						t.Fatal(err)
					}
				}
			}
			session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
				TrickleICE: tc.policy, RecvInfo: tc.willing,
			})
			request := sessionSendInvite(t, session, nil, transport, peer)
			if option := reliableContains(request, "Supported", trickleICEOption); option != tc.wantOption {
				t.Fatalf("Supported trickle-ice = %t, want %t", option, tc.wantOption)
			}
			if option := reliableContains(request, "Require", trickleICEOption); option != (tc.policy == invite.TrickleICERequired) {
				t.Fatalf("Require trickle-ice = %t for policy %v", option, tc.policy)
			}
			requireTrickleRows(t, request, tc.rows...)
			if support := endpoint.HasCapability(sip.HeaderSupported, []byte(trickleICEOption)); support != tc.advertise {
				t.Fatalf("endpoint capability = %t with explicit advertisement %t", support, tc.advertise)
			}
		})
	}
}

func TestTrickleCoreOptionsAndInviteAdvertisement(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
	transport, peer := sessionUDP(t, endpoint)
	completed := make(chan error, 4)
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "trickle-core-advertisement-test",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			result, pending, err := endpoint.Respond(t.Context(), in, 200, "OK", nil, nil, sipforge.ResponseSendOptions{}, nil)
			if err == nil && !pending {
				err = result.Err
			}
			completed <- err
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, advertised := range []bool{false, true} {
		if advertised {
			if err := service.AdvertiseTrickleICE(); err != nil {
				t.Fatal(err)
			}
		}
		for _, methodName := range []string{"OPTIONS", "INVITE"} {
			method, err := sip.BorrowMethod([]byte(methodName))
			if err != nil {
				t.Fatal(err)
			}
			peerAddress := sessionPeerAddress(peer).String()
			out, err := endpoint.NewRequest(sipforge.RequestSpec{
				Method: method, TargetText: []byte("sip:peer@" + peerAddress),
				FromText: []byte("<sip:local@example.test>;tag=trickle-core"), ToText: []byte("<sip:peer@example.test>"),
			})
			if err != nil {
				t.Fatal(err)
			}
			result, pending, err := endpoint.SendRequest(t.Context(), out, sipforge.StatelessOptions{Transport: transport}, nil)
			if err != nil {
				out.Release()
				t.Fatal(err)
			}
			if !pending && result.Err != nil {
				t.Fatal(result.Err)
			}
			_, request := sessionUDPRequest(t, peer, method.Kind())
			if got := reliableContains(request, "Supported", trickleICEOption); got != advertised {
				t.Fatalf("core %s request support = %t, want %t", methodName, got, advertised)
			}
			requireTrickleRows(t, request)

			target := "sip:callee@" + transport.LocalAddr().String()
			raw := fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-trickle-%s-%t;rport\r\nMax-Forwards: 70\r\nFrom: <sip:caller@example.test>;tag=raw\r\nTo: <sip:callee@example.test>\r\nCall-ID: trickle-raw-%s-%t@example.test\r\nCSeq: 87 %s\r\nContent-Length: 0\r\n\r\n",
				methodName, target, peerAddress, methodName, advertised, methodName, advertised, methodName)
			sessionUDPWrite(t, peer, transport.LocalAddr(), raw)
			_, response := sessionUDPRead(t, peer)
			if err := sessionEvent(t, completed); err != nil {
				t.Fatal(err)
			}
			if response.StatusCode() != 200 || sessionHeader(response, "CSeq") != "87 "+methodName {
				t.Fatalf("core response = %d, CSeq %q", response.StatusCode(), sessionHeader(response, "CSeq"))
			}
			if got := reliableContains(response, "Supported", trickleICEOption); got != advertised {
				t.Fatalf("core %s response support = %t, want %t", methodName, got, advertised)
			}
			requireTrickleRows(t, response)
		}
	}
}

func TestTrickleVerifyRequirePreparesUnsent420(t *testing.T) {
	for _, tc := range []struct {
		name        string
		policy      invite.TrickleICEPolicy
		reliability invite.ReliabilityPolicy
		timer       invite.SessionTimerPolicy
	}{
		{name: "disabled"},
		{name: "accept locally", policy: invite.TrickleICESupported},
		{name: "required locally", policy: invite.TrickleICERequired},
		{name: "420 precedes locally required reliable progress", reliability: invite.ReliabilityRequired},
		{name: "420 precedes locally required session timer", timer: invite.SessionTimerRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
			transport, peer := sessionUDP(t, endpoint)
			if tc.reliability != invite.ReliabilityDisabled {
				if err := service.EnableReliableProgress(); err != nil {
					t.Fatal(err)
				}
			}
			if tc.timer != invite.SessionTimerDisabled {
				if err := service.EnableSessionTimers(); err != nil {
					t.Fatal(err)
				}
			}
			type verification struct {
				result invite.Verification
				err    error
				in     *sipforge.ReceiveContext
				ownErr error
			}
			results := make(chan verification, 1)
			_, err := endpoint.RegisterModule(sipforge.Module{
				Name: "trickle-verify-require-test",
				ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
					result, err := service.VerifyInvite(in, invite.VerifyOptions{
						TrickleICE: tc.policy, PrepareRejection: true, Reliability: tc.reliability,
						SessionTimer: invite.SessionTimerOptions{Policy: tc.timer},
					})
					owned, ownErr := in.Clone()
					results <- verification{result, err, owned, ownErr}
					return true
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			addr := sessionPeerAddress(peer).String()
			wire := sessionWireInvite("sip:callee@"+transport.LocalAddr().String(), "sip:caller@"+addr, addr, "UDP", "Require: trickle-ice\r\n"+sdpField, []byte(fullDescription))
			sessionUDPWrite(t, peer, transport.LocalAddr(), wire)
			verified := sessionEvent(t, results)
			if verified.ownErr != nil {
				t.Fatal(verified.ownErr)
			}
			defer verified.in.Release()
			out := verified.result.Response
			defer func() {
				if out != nil {
					out.Release()
				}
			}()
			sessionUDPQuiet(t, peer, 25*time.Millisecond)
			if tc.policy != invite.TrickleICEDisabled {
				if verified.err != nil || out != nil {
					t.Fatalf("supporting VerifyInvite: response %v, error %v", out, verified.err)
				}
				requireDescription(t, verified.result.Offer, []byte(fullDescription))
				return
			}
			if verified.err == nil || out == nil || out.Message().StatusCode() != 420 ||
				!slices.Equal(sessionVerifyFieldValues(out.Message(), "Unsupported"), []string{trickleICEOption}) {
				t.Fatalf("disabled VerifyInvite = %+v, error %v", verified.result, verified.err)
			}
			result, pending, err := endpoint.SendResponse(t.Context(), out, verified.in, sipforge.ResponseSendOptions{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			out = nil
			if !pending && result.Err != nil {
				t.Fatal(result.Err)
			}
			_, rejected := sessionUDPRead(t, peer)
			if rejected.StatusCode() != 420 || !slices.Equal(sessionVerifyFieldValues(rejected, "Unsupported"), []string{trickleICEOption}) {
				t.Fatalf("wire rejection = %d, Unsupported %q", rejected.StatusCode(), sessionHeader(rejected, "Unsupported"))
			}
		})
	}
}
