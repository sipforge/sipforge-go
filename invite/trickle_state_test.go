package invite

import (
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
)

func TestTrickleCommitUsesTheLatestEvidenceInEachDirection(t *testing.T) {
	key := sipforge.DialogKey{CallID: "one", LocalTag: "local", RemoteTag: "peer"}
	start := time.Unix(1, 0)
	willing := InfoPackageSet{Present: true, Packages: []string{trickleOption}}
	withdrawn := InfoPackageSet{Present: true}

	var commit trickleCommit
	commit.apply(trickleBranch{key: key, local: willing, remote: willing}, start)
	commit.apply(trickleBranch{key: key, err: ErrInvalidTrickleICE}, start.Add(3*time.Second))
	commit.apply(trickleBranch{key: key, local: willing}, start.Add(2*time.Second))
	commit.apply(trickleBranch{
		key: key, local: withdrawn, remote: withdrawn, peer: sipforge.CapabilitySupported,
	}, start.Add(time.Second))

	info := commit.info(TrickleICESupported)
	if !sameRecvInfo(info.LocalRecvInfo, willing) || !sameRecvInfo(info.PeerRecvInfo, withdrawn) ||
		info.PeerSupport != sipforge.CapabilitySupported || info.Consistent {
		t.Fatalf("out-of-order evidence = %+v", info)
	}

	key.RemoteTag = "other"
	commit.apply(trickleBranch{key: key, err: ErrInvalidTrickleICE, remote: willing}, start.Add(4*time.Second))
	info = commit.info(TrickleICESupported)
	if info.LocalRecvInfo.Present || info.PeerRecvInfo.Present || info.Consistent ||
		info.PeerSupport != sipforge.CapabilityUnknown {
		t.Fatalf("another branch inherited evidence: %+v", info)
	}
}
