package invite

import (
	"errors"
	"slices"
	"testing"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
)

const (
	trickleMediaInitialCandidate = "initial 1 UDP 2122260223 192.0.2.1 5000 typ host"
	trickleMediaDuplicate        = "different 1 udp 2122260222 192.0.2.1 5000 typ host"
	trickleMediaSecondCandidate  = "second 1 UDP 2122260221 192.0.2.2 5002 typ host"
	trickleMediaThirdCandidate   = "third 1 UDP 2122260220 192.0.2.3 5004 typ host"
)

var trickleMediaTestCredentials = ICECredentials{UsernameFragment: "gen1", Password: "passwordOfTheInitialGeneration"}

func trickleMediaTestSDP(t *testing.T, candidates ...string) *sdp.SessionDescription {
	t.Helper()
	description := new(sdp.SessionDescription)
	if err := description.Unmarshal([]byte("v=0\r\no=- 1 4 IN IP4 192.0.2.1\r\ns=-\r\nc=IN IP4 192.0.2.1\r\n" +
		"t=0 0\r\na=ice-ufrag:gen1\r\na=ice-pwd:passwordOfTheInitialGeneration\r\n" +
		"m=audio 5000 RTP/AVP 0\r\na=mid:one\r\nm=video 5002 RTP/AVP 31\r\na=mid:two\r\n")); err != nil {
		t.Fatal(err)
	}
	for i, raw := range candidates {
		description.MediaDescriptions[i].Attributes = append(description.MediaDescriptions[i].Attributes, sdp.NewAttribute(sdp.AttrKeyCandidate, raw))
	}
	return description
}

func TestTrickleMediaDeltasKeepWireOrderAndSuppressEarlierCandidates(t *testing.T) {
	var receive trickleMediaDirection
	key := sipforge.DialogKey{CallID: "one", LocalTag: "local", RemoteTag: "peer"}
	if err := receive.sync(trickleMediaTestSDP(t, trickleMediaInitialCandidate)); err != nil {
		t.Fatal(err)
	}
	report := TrickleFragment{Credentials: trickleMediaTestCredentials, Media: []TrickleMediaFragment{
		{MID: "two", Candidates: []string{trickleMediaThirdCandidate}},
		{MID: "absent", Candidates: []string{trickleMediaSecondCandidate}},
		{MID: "one", Candidates: []string{trickleMediaDuplicate, trickleMediaSecondCandidate}, EndOfCandidates: true},
	}}
	events := receive.receive(key, report, nil)
	if len(events) != 2 || events[0].Dialog != key || events[0].MID != "two" || events[1].MID != "one" ||
		!slices.Equal(events[0].Candidates, []string{trickleMediaThirdCandidate}) ||
		!slices.Equal(events[1].Candidates, []string{trickleMediaSecondCandidate}) ||
		events[0].EndOfCandidates || !events[1].EndOfCandidates {
		t.Fatalf("first report events = %+v", events)
	}
	events[0].Candidates[0] = "changed by application"
	report.Media[2].Candidates = append(report.Media[2].Candidates, trickleMediaThirdCandidate)
	if events := receive.receive(key, report, nil); len(events) != 0 {
		t.Fatalf("repeat with an addition to a closed section produced events: %+v", events)
	}
	if err := receive.sync(trickleMediaTestSDP(t, trickleMediaInitialCandidate)); err != nil {
		t.Fatal(err)
	}
	if events := receive.receive(key, report, nil); len(events) != 0 {
		t.Fatalf("repeated full SDP cleared state: %+v", events)
	}
}

func TestTrickleMediaRejectsSingleCredentialChangeAndIgnoresOldGeneration(t *testing.T) {
	var receive trickleMediaDirection
	initial := trickleMediaTestSDP(t, trickleMediaInitialCandidate)
	if err := receive.sync(initial); err != nil {
		t.Fatal(err)
	}
	current := trickleMediaTestSDP(t)
	current.Attributes[0].Value = "gen2"
	if err := receive.sync(current); !errors.Is(err, ErrInvalidICE) {
		t.Fatalf("changing only username fragment = %v", err)
	}
	current.Attributes[1].Value = "newPasswordForAnotherGeneration"
	if err := receive.sync(current); err != nil {
		t.Fatal(err)
	}
	report := TrickleFragment{Credentials: trickleMediaTestCredentials, EndOfCandidates: true}
	if events := receive.receive(sipforge.DialogKey{}, report, nil); len(events) != 0 {
		t.Fatalf("old session completion produced events: %+v", events)
	}
	report.Credentials = ICECredentials{UsernameFragment: current.Attributes[0].Value, Password: current.Attributes[1].Value}
	events := receive.receive(sipforge.DialogKey{}, report, nil)
	if len(events) != 2 || events[0].MID != "one" || events[1].MID != "two" ||
		!events[0].EndOfCandidates || !events[1].EndOfCandidates {
		t.Fatalf("new session completion = %+v", events)
	}
}

func TestTrickleMediaCompletionRespectsExplicitMediaCredentials(t *testing.T) {
	var receive trickleMediaDirection
	description := trickleMediaTestSDP(t)
	override := ICECredentials{UsernameFragment: "gen2", Password: "passwordOfAnIndependentMedia"}
	medium := description.MediaDescriptions[1]
	medium.Attributes = append(medium.Attributes, sdp.NewAttribute(iceUfragAttribute, override.UsernameFragment),
		sdp.NewAttribute(icePasswordAttribute, override.Password))
	if err := receive.sync(description); err != nil {
		t.Fatal(err)
	}
	report := TrickleFragment{Credentials: trickleMediaTestCredentials, EndOfCandidates: true}
	events := receive.receive(sipforge.DialogKey{}, report, nil)
	if len(events) != 1 || events[0].MID != "one" || !events[0].EndOfCandidates {
		t.Fatalf("default-scope completion = %+v", events)
	}
	report.Media = []TrickleMediaFragment{{MID: "two", Credentials: override, Candidates: []string{trickleMediaSecondCandidate}}}
	events = receive.receive(sipforge.DialogKey{}, report, nil)
	if len(events) != 1 || events[0].MID != "two" || events[0].Credentials != override || !events[0].EndOfCandidates ||
		!slices.Equal(events[0].Candidates, []string{trickleMediaSecondCandidate}) {
		t.Fatalf("override-scope completion = %+v", events)
	}
}

func TestTrickleMediaMatchesEachDeclaredCredentialScope(t *testing.T) {
	var receive trickleMediaDirection
	description := trickleMediaTestSDP(t)
	audioOverride := ICECredentials{UsernameFragment: "gen2"}
	videoOverride := ICECredentials{Password: trickleMediaTestCredentials.Password}
	audio, video := description.MediaDescriptions[0], description.MediaDescriptions[1]
	audio.Attributes = append(audio.Attributes, sdp.NewAttribute(iceUfragAttribute, audioOverride.UsernameFragment))
	video.Attributes = append(video.Attributes, sdp.NewAttribute(icePasswordAttribute, videoOverride.Password))
	if err := receive.sync(description); err != nil {
		t.Fatal(err)
	}

	for _, report := range []TrickleFragment{
		{Media: []TrickleMediaFragment{{
			MID: "one", Credentials: effectiveTrickleCredentials(trickleMediaTestCredentials, audioOverride),
			Candidates: []string{trickleMediaSecondCandidate}, EndOfCandidates: true,
		}}},
		{Credentials: trickleMediaTestCredentials, Media: []TrickleMediaFragment{{
			MID: "one", Credentials: effectiveTrickleCredentials(trickleMediaTestCredentials, audioOverride),
			Candidates: []string{trickleMediaSecondCandidate}, EndOfCandidates: true,
		}}},
		{Credentials: trickleMediaTestCredentials, EndOfCandidates: true, Media: []TrickleMediaFragment{{
			MID: "two", Candidates: []string{trickleMediaThirdCandidate},
		}}},
		{Credentials: trickleMediaTestCredentials, EndOfCandidates: true},
	} {
		if events := receive.receive(sipforge.DialogKey{}, report, nil); len(events) != 0 {
			t.Fatalf("mismatched declaration produced candidate effects: %+v", events)
		}
	}

	report := TrickleFragment{Credentials: trickleMediaTestCredentials, EndOfCandidates: true, Media: []TrickleMediaFragment{
		{MID: "two", Credentials: videoOverride, Candidates: []string{trickleMediaThirdCandidate}},
		{MID: "one", Credentials: audioOverride, Candidates: []string{trickleMediaSecondCandidate}},
	}}
	events := receive.receive(sipforge.DialogKey{}, report, nil)
	if len(events) != 2 || events[0].MID != "two" || events[0].Credentials != trickleMediaTestCredentials ||
		events[1].MID != "one" || events[1].Credentials != effectiveTrickleCredentials(trickleMediaTestCredentials, audioOverride) ||
		!slices.Equal(events[0].Candidates, []string{trickleMediaThirdCandidate}) ||
		!slices.Equal(events[1].Candidates, []string{trickleMediaSecondCandidate}) ||
		!events[0].EndOfCandidates || !events[1].EndOfCandidates {
		t.Fatalf("reverse-order matching overrides = %+v", events)
	}
}

func TestTrickleMediaRelocatedCredentialRetainsGenerationState(t *testing.T) {
	var receive trickleMediaDirection
	initial := trickleMediaTestSDP(t)
	if err := receive.sync(initial); err != nil {
		t.Fatal(err)
	}
	report := TrickleFragment{Credentials: trickleMediaTestCredentials, Media: []TrickleMediaFragment{{
		MID: "one", Candidates: []string{trickleMediaSecondCandidate},
	}}}
	if events := receive.receive(sipforge.DialogKey{}, report, nil); len(events) != 1 {
		t.Fatalf("initial candidate = %+v", events)
	}

	next := trickleMediaTestSDP(t)
	next.Attributes = slices.DeleteFunc(next.Attributes, func(a sdp.Attribute) bool { return a.Key == icePasswordAttribute })
	for _, medium := range next.MediaDescriptions {
		medium.Attributes = append(medium.Attributes, sdp.NewAttribute(icePasswordAttribute, trickleMediaTestCredentials.Password))
	}
	if err := receive.sync(next); err != nil {
		t.Fatal(err)
	}
	report.Media[0].Candidates = append(report.Media[0].Candidates, trickleMediaThirdCandidate)
	report.Media[0].EndOfCandidates = true
	if events := receive.receive(sipforge.DialogKey{}, report, nil); len(events) != 0 {
		t.Fatalf("previous declaration accepted after scope change: %+v", events)
	}

	report.Credentials.Password = ""
	report.Media[0].Credentials.Password = trickleMediaTestCredentials.Password
	events := receive.receive(sipforge.DialogKey{}, report, nil)
	if len(events) != 1 || events[0].Credentials != trickleMediaTestCredentials ||
		!slices.Equal(events[0].Candidates, []string{trickleMediaThirdCandidate}) || !events[0].EndOfCandidates {
		t.Fatalf("matching new declaration lost retained generation: %+v", events)
	}
}

func TestTrickleMediaSeedsHistoryBeforeAnyINFO(t *testing.T) {
	record := &sessionRecord{options: SessionOptions{TrickleICE: TrickleICESupported}}
	key := sipforge.DialogKey{CallID: "one", LocalTag: "local", RemoteTag: "peer"}
	initial := trickleMediaTestSDP(t, trickleMediaInitialCandidate)
	video := initial.MediaDescriptions[1]
	video.Attributes = append(video.Attributes, sdp.NewPropertyAttribute(sdp.AttrKeyEndOfCandidates))
	record.seedTrickleDescriptionsLocked(key, initial, nil)
	record.seedTrickleDescriptionsLocked(key, nil, initial)

	// No INFO or queue operation observed the earlier full descriptions.
	next := trickleMediaTestSDP(t)
	record.seedTrickleDescriptionsLocked(key, next, next)
	branch := record.trickleMedia.branches[key]
	if branch == nil {
		t.Fatal("wire descriptions did not seed their branch")
	}
	fragment := branch.local.fragment(&branch.remote)
	if len(fragment.Media) != 2 || !slices.Equal(fragment.Media[0].Candidates, []string{trickleMediaInitialCandidate}) ||
		!fragment.Media[1].EndOfCandidates {
		t.Fatalf("local cumulative state lost earlier full SDP effects: %+v", fragment.Media)
	}
	events := branch.remote.receive(key, TrickleFragment{Credentials: trickleMediaTestCredentials, Media: []TrickleMediaFragment{
		{MID: "two", Candidates: []string{trickleMediaThirdCandidate}},
		{MID: "one", Candidates: []string{trickleMediaDuplicate, trickleMediaSecondCandidate}},
	}}, &branch.local)
	if len(events) != 1 || events[0].MID != "one" || !slices.Equal(events[0].Candidates, []string{trickleMediaSecondCandidate}) {
		t.Fatalf("remote effects did not retain previous duplicate and closure state: %+v", events)
	}
}

func TestTrickleMediaReportsOnlyNegotiatedSections(t *testing.T) {
	offer := trickleMediaTestSDP(t, trickleMediaInitialCandidate)
	for _, mode := range []string{"rejected", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			answer := trickleMediaTestSDP(t)
			video := answer.MediaDescriptions[1]
			switch mode {
			case "rejected":
				video.MediaName.Port.Value = 0
			case "mismatch":
				video.Attributes = append(video.Attributes, sdp.NewPropertyAttribute(iceMismatchAttribute))
			}
			var offerer, answerer trickleMediaBranch
			if err := offerer.sync(offer, nil); err != nil {
				t.Fatal(err)
			}
			if got := offerer.local.fragment(&offerer.remote); len(got.Media) != 2 {
				t.Fatalf("offer-only report = %+v", got)
			}
			if err := answerer.sync(nil, offer); err != nil {
				t.Fatal(err)
			}
			earlyReport := TrickleFragment{Credentials: trickleMediaTestCredentials, Media: []TrickleMediaFragment{{
				MID: "two", Candidates: []string{trickleMediaInitialCandidate},
			}}}
			if got := answerer.remote.receive(sipforge.DialogKey{}, earlyReport, &answerer.local); len(got) != 1 || got[0].MID != "two" {
				t.Fatalf("offer-only receive = %+v", got)
			}
			if err := offerer.sync(offer, answer); err != nil {
				t.Fatal(err)
			}
			if err := answerer.sync(answer, offer); err != nil {
				t.Fatal(err)
			}
			report := TrickleFragment{Credentials: trickleMediaTestCredentials, EndOfCandidates: true, Media: []TrickleMediaFragment{
				{MID: "two", Candidates: []string{trickleMediaThirdCandidate}},
				{MID: "one", Candidates: []string{trickleMediaSecondCandidate}},
			}}
			additions, changed, err := offerer.local.withAdditions(report, &offerer.remote)
			if err != nil || !changed {
				t.Fatalf("negotiated additions = %t, %v", changed, err)
			}
			outgoing := additions.fragment(&offerer.remote)
			if len(outgoing.Media) != 1 || outgoing.Media[0].MID != "one" || !outgoing.Media[0].EndOfCandidates ||
				!slices.Equal(outgoing.Media[0].Candidates, []string{trickleMediaInitialCandidate, trickleMediaSecondCandidate}) ||
				additions.media["two"].closed || len(additions.media["two"].candidates) != 0 {
				t.Fatalf("outgoing report altered excluded MID: %+v", outgoing)
			}
			// A root completion also skips an excluded section when it is
			// omitted from the received fragment.
			report.Media = report.Media[1:]
			events := answerer.remote.receive(sipforge.DialogKey{}, report, &answerer.local)
			if len(events) != 1 || events[0].MID != "one" || !events[0].EndOfCandidates ||
				!slices.Equal(events[0].Candidates, []string{trickleMediaSecondCandidate}) || answerer.remote.media["two"].closed {
				t.Fatalf("received root completion altered excluded MID: %+v", events)
			}
			if events := answerer.remote.receive(sipforge.DialogKey{}, earlyReport, &answerer.local); len(events) != 0 {
				t.Fatalf("report for excluded MID produced effects: %+v", events)
			}
		})
	}
}

func TestTrickleMediaRetainsOnlyUnwrittenReportsForRetry(t *testing.T) {
	record := &sessionRecord{options: SessionOptions{TrickleICE: TrickleICESupported}}
	key := sipforge.DialogKey{CallID: "one", LocalTag: "local", RemoteTag: "peer"}
	local := trickleMediaTestSDP(t, trickleMediaInitialCandidate)
	record.seedTrickleDescriptionsLocked(key, local, nil)
	branch := record.trickleMedia.branches[key]
	report := TrickleFragment{Credentials: trickleMediaTestCredentials, Media: []TrickleMediaFragment{{
		MID: "one", Candidates: []string{trickleMediaSecondCandidate},
	}}}
	additions, changed, err := branch.local.withAdditions(report, nil)
	if err != nil || !changed {
		t.Fatalf("first candidate admission = %t, %v", changed, err)
	}
	branch.local = additions
	failed := &trickleMediaSend{key: key, fragment: branch.local.fragment(nil)}
	record.trickleMedia.pending = failed
	record.settleTrickleSendLocked(failed)
	if record.trickleMedia.pending != nil || record.trickleMedia.startQueued || branch.retry != failed ||
		!slices.Equal(record.trickleMedia.queued, []sipforge.DialogKey{key}) {
		t.Fatal("an unwritten report was lost or immediately retried")
	}
	if _, changed, err := branch.local.withAdditions(report, nil); err != nil || changed || !branch.hasCurrentRetry() {
		t.Fatalf("explicit repeat could not identify unwritten candidate state: %t, %v", changed, err)
	}
	record.scheduleTrickleBranchLocked(key)
	if branch.retry != nil || !slices.Equal(record.trickleMedia.queued, []sipforge.DialogKey{key}) {
		t.Fatal("the explicit retry did not promote the sole queued branch")
	}
	record.trickleMedia.queued = nil
	written := &trickleMediaSend{key: key, fragment: failed.fragment, reported: true}
	record.trickleMedia.pending = written
	record.settleTrickleSendLocked(written)
	if branch.retry != nil || len(record.trickleMedia.queued) != 0 {
		t.Fatal("a written report was queued to retry")
	}
	record.trickleMedia.pending = failed
	record.settleTrickleSendLocked(failed)
	restart := trickleMediaTestSDP(t)
	restart.Attributes[0].Value = "gen2"
	restart.Attributes[1].Value = "newPasswordForAnotherGeneration"
	record.seedTrickleDescriptionsLocked(key, restart, nil)
	if branch.hasCurrentRetry() {
		t.Fatal("failure carried retry eligibility into a restarted generation")
	}
}

func TestTrickleMediaCumulativeReportAndAdmissionAreIndependent(t *testing.T) {
	var send trickleMediaDirection
	initial := trickleMediaTestSDP(t, trickleMediaInitialCandidate)
	if err := send.sync(initial); err != nil {
		t.Fatal(err)
	}
	first, changed, err := send.withAdditions(TrickleFragment{
		Credentials: trickleMediaTestCredentials,
		Media:       []TrickleMediaFragment{{MID: "one", Candidates: []string{trickleMediaSecondCandidate}}},
	}, nil)
	if err != nil || !changed {
		t.Fatalf("first additions = %t, %v", changed, err)
	}
	fragmentOne := first.fragment(nil)
	if len(fragmentOne.Media) != 2 || fragmentOne.Credentials != trickleMediaTestCredentials ||
		fragmentOne.Media[0].Credentials != (ICECredentials{}) || fragmentOne.Media[0].MediaLine != "audio 5000 RTP/AVP 0" ||
		!slices.Equal(fragmentOne.Media[0].Candidates, []string{trickleMediaInitialCandidate, trickleMediaSecondCandidate}) {
		t.Fatalf("first fragment = %+v", fragmentOne)
	}
	first.recordReport(fragmentOne)
	second, changed, err := first.withAdditions(TrickleFragment{
		Credentials: trickleMediaTestCredentials,
		Media:       []TrickleMediaFragment{{MID: "one", Candidates: []string{trickleMediaThirdCandidate}, EndOfCandidates: true}},
	}, nil)
	if err != nil || !changed {
		t.Fatalf("second additions = %t, %v", changed, err)
	}
	fragmentTwo := second.fragment(nil)
	if !slices.Equal(fragmentTwo.Media[0].Candidates, []string{trickleMediaInitialCandidate, trickleMediaSecondCandidate, trickleMediaThirdCandidate}) ||
		!slices.Equal(second.media["one"].reported, fragmentOne.Media[0].Candidates) ||
		!fragmentTwo.Media[0].EndOfCandidates || second.media["one"].reportedClosed {
		t.Fatalf("second fragment = %+v, report state = %+v", fragmentTwo, second.media["one"])
	}
	second.recordReport(fragmentTwo)
	missing, err := missingTrickleCandidates([]string{trickleMediaDuplicate}, second.media["one"].reported)
	if err != nil || !slices.Equal(missing, []string{trickleMediaSecondCandidate, trickleMediaThirdCandidate}) {
		t.Fatalf("full SDP supplement = %q, %v", missing, err)
	}
}
