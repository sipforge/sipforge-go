package invite

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func parseRedirectTestURI(t *testing.T, value string) *sip.URI {
	t.Helper()
	target, err := sip.ParseURI([]byte(value), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func parseRedirectTestResponse(t *testing.T, fields ...string) *sip.Message {
	t.Helper()
	wire := "SIP/2.0 302 Moved Temporarily\r\n" + strings.Join(fields, "\r\n") + "\r\nContent-Length: 0\r\n\r\n"
	message, err := sip.Parse([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func requireRedirectTestNext(t *testing.T, targets *redirectTargets, expected string) *sip.URI {
	t.Helper()
	target := targets.next()
	if !target.Match(parseRedirectTestURI(t, expected), sip.SIPURIMatchOptions{Protocol: true}) {
		t.Fatalf("next redirect target = %v, want %s", target, expected)
	}
	return target
}

func TestRedirectTargetsMergeStablePreference(t *testing.T) {
	original := parseRedirectTestURI(t, "sip:a@example.net;transport=udp")
	targets := newRedirectTargets(original, 10)
	origSIP, _ := original.AsSIPURI()
	if err := origSIP.SetScheme(sip.SchemeSIPS); err != nil {
		t.Fatal(err)
	}
	targets.add(parseRedirectTestResponse(t,
		`Contact: <sip:a@EXAMPLE.net;transport=UDP>, "Quoted, Name" <sip:b@example.net>;q=0.9, <sip:c@example.net>;q=0.2`,
		`m: <sip:a@example.net;transport=tcp>;q=0.2, <sip:z@example.net>;q=0`,
	))
	first := requireRedirectTestNext(t, &targets, "sip:b@example.net")
	firstSIP, _ := first.AsSIPURI()
	if err := firstSIP.SetScheme(sip.SchemeSIPS); err != nil {
		t.Fatal(err)
	}
	targets.add(parseRedirectTestResponse(t,
		`Contact: <sip:b@EXAMPLE.net>, <sip:c@example.net>;q=1, <sip:d@example.net>, <sip:e@example.net>;q=0.2`,
	))
	for _, next := range []string{
		"sip:d@example.net", "sip:c@example.net", "sip:a@example.net;transport=tcp", "sip:e@example.net", "sip:z@example.net",
	} {
		requireRedirectTestNext(t, &targets, next)
	}
	if got := targets.next(); got != nil {
		t.Fatalf("exhausted redirect returned %v", got)
	}
}

func TestRedirectTargetsSensitiveContactEligibility(t *testing.T) {
	targets := newRedirectTargets(parseRedirectTestURI(t, "sips:origin@example.net"), 4)
	targets.add(parseRedirectTestResponse(t, `Contact: *`))
	targets.add(parseRedirectTestResponse(t,
		`Contact: <sip:clear@example.net;transport=tls>, <tel:+12025550123>, <https://example.net>`,
		`Contact: <sips:udp@example.net;transport=udp>, <sips:outside@example.net;transport=sctp>`,
		`Contact: <sips:method@example.net;%6dethod=BYE>, <sips:header@example.net?Subject=hidden>`,
		`Contact: <sips:expired@example.net>;expires=0, <sips:next@example.net>;expires=20`,
	))
	requireRedirectTestNext(t, &targets, "sips:next@example.net")
	if got := targets.next(); got != nil {
		t.Fatalf("ineligible Contact entered the traversal: %v", got)
	}
}

func TestRedirectTargetsLimitIncludesSeenTargets(t *testing.T) {
	original := parseRedirectTestURI(t, "sip:origin@example.net")
	for _, limit := range []int{1, 3, 0} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			targets := newRedirectTargets(original, limit)
			maximum := limit
			if maximum == 0 {
				maximum = 64
			}
			for i := range maximum + 1 {
				response := parseRedirectTestResponse(t, fmt.Sprintf("Contact: <sip:candidate%d@example.net>", i))
				targets.add(response)
				if i < maximum-1 {
					requireRedirectTestNext(t, &targets, fmt.Sprintf("sip:candidate%d@example.net", i))
				} else if target := targets.next(); target != nil {
					t.Fatalf("target %d exceeded configured limit %d: %v", i, maximum, target)
				}
			}
		})
	}
}

func TestRedirectTargetsContactExpiryOverridesResponse(t *testing.T) {
	targets := newRedirectTargets(parseRedirectTestURI(t, "sip:origin@example.net"), 4)
	targets.add(parseRedirectTestResponse(t,
		`Contact: <sip:default-zero@example.net>, <sip:explicit-positive@example.net>;expires=60;q=0`,
		`Expires: 0`,
	))
	requireRedirectTestNext(t, &targets, "sip:explicit-positive@example.net")
	targets.add(parseRedirectTestResponse(t,
		`Expires: 60`,
		`Contact: <sip:explicit-zero@example.net>;expires=0`,
	))
	if got := targets.next(); got != nil {
		t.Fatalf("zero expiry entered the traversal: %v", got)
	}
}

func TestRedirectTargetsExpiryUsesReceiptAndOutlivesQueueSelection(t *testing.T) {
	targets := newRedirectTargets(parseRedirectTestURI(t, "sip:origin@example.net"), 8)
	receivedAt := time.Unix(1000, 0)
	now := receivedAt.Add(time.Second)
	targets.now = func() time.Time { return now }
	targets.addAt(parseRedirectTestResponse(t,
		`Expires: 2`,
		`Contact: <sip:deferred@example.net>, <sip:queued@example.net>;q=0.8`,
		`Contact: <sip:persistent@example.net>;q=0.5;expires=4, <sip:already-expired@example.net>;expires=1`,
	), receivedAt)
	deferred := requireRedirectTestNext(t, &targets, "sip:deferred@example.net")
	if targets.expired(deferred) {
		t.Fatal("target expired before the response's deadline")
	}

	now = receivedAt.Add(2 * time.Second)
	if !targets.expired(deferred) {
		t.Fatal("popped target remained eligible at its deadline")
	}
	persistent := requireRedirectTestNext(t, &targets, "sip:persistent@example.net")
	if targets.expired(persistent) {
		t.Fatal("response lifetime overrode a longer Contact lifetime")
	}
	if got := targets.next(); got != nil {
		t.Fatalf("expired queued target reached policy: %v", got)
	}

	now = receivedAt.Add(4 * time.Second)
	if !targets.expired(persistent) {
		t.Fatal("Contact remained eligible at its own deadline")
	}
	targets.add(parseRedirectTestResponse(t, `Contact: <sip:deferred@example.net>`))
	if got := targets.next(); got != nil {
		t.Fatalf("an expired visited target reentered traversal: %v", got)
	}
}

func TestRedirectTargetsRejectsIncompatibleSIPSUpgrade(t *testing.T) {
	targets := newRedirectTargets(parseRedirectTestURI(t, "sip:origin@example.net"), 4)
	targets.rejectSIPS = true
	targets.add(parseRedirectTestResponse(t, `Contact: <sips:upgrade@example.net>, <sip:compatible@example.net>`))
	requireRedirectTestNext(t, &targets, "sip:compatible@example.net")
	if got := targets.next(); got != nil {
		t.Fatalf("incompatible SIPS upgrade entered traversal: %v", got)
	}
}

func TestRedirectTargetsLimitFavorsBestContactInResponse(t *testing.T) {
	targets := newRedirectTargets(parseRedirectTestURI(t, "sip:origin@example.net"), 2)
	targets.add(parseRedirectTestResponse(t,
		`Contact: <sip:early@example.net>;q=0.1, <sip:early@EXAMPLE.net>;q=1`,
		`Contact: <sip:preferred@example.net>, <sip:equal-but-later@example.net>;q=1`,
	))
	requireRedirectTestNext(t, &targets, "sip:preferred@example.net")
	if got := targets.next(); got != nil {
		t.Fatalf("target exceeded the remaining traversal slot: %v", got)
	}
}

func TestRedirectTargetsLimitKeepsAlreadyAdmittedContacts(t *testing.T) {
	targets := newRedirectTargets(parseRedirectTestURI(t, "sip:origin@example.net"), 3)
	targets.add(parseRedirectTestResponse(t, `Contact: <sip:earlier@example.net>;q=0.1`))
	targets.add(parseRedirectTestResponse(t,
		`Contact: <sip:less-preferred@example.net>;q=0.2, <sip:preferred@example.net>;q=0.9`,
		`Contact: <sip:earlier@example.net>;q=1`,
	))
	requireRedirectTestNext(t, &targets, "sip:preferred@example.net")
	requireRedirectTestNext(t, &targets, "sip:earlier@example.net")
	if got := targets.next(); got != nil {
		t.Fatalf("target exceeded the remaining traversal slot: %v", got)
	}
}
