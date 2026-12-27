package dns

import (
	"fmt"
	"net/netip"
	"slices"
	"time"
)

const (
	maxResolverPeers         = 8
	maxResolverTransmissions = 3
	maxResolverRetryDelay    = time.Minute
)

// Settings configures the resolver's numeric UDP peers, retry and cache
// policy. An empty Servers slice enables cache-only use. Zero RetryDelay
// or Transmissions selects its default. Transmissions includes the initial
// send with a maximum of three sends per peer. Up to eight peers are allowed.
// A zero MaxTTL disables all cache storage. A zero NegativeTTL disables finite
// negative and empty response storage.
type Settings struct {
	Servers       []netip.AddrPort
	RetryDelay    time.Duration
	Transmissions int
	MaxTTL        time.Duration
	NegativeTTL   time.Duration
}

// DefaultSettings returns a one-second retry delay, a three-send budget,
// and five-minute positive and thirty-second negative cache lifetimes.
// Supply the numeric peers separately if network resolution is needed.
func DefaultSettings() Settings {
	return Settings{
		RetryDelay: time.Second, Transmissions: 3,
		MaxTTL: 5 * time.Minute, NegativeTTL: 30 * time.Second,
	}
}

func prepareSettings(settings Settings) (Settings, error) {
	defaults := DefaultSettings()
	if settings.RetryDelay == 0 {
		settings.RetryDelay = defaults.RetryDelay
	}
	if settings.Transmissions == 0 {
		settings.Transmissions = defaults.Transmissions
	}
	switch {
	case settings.RetryDelay < 0 || settings.RetryDelay > maxResolverRetryDelay:
		return Settings{}, fmt.Errorf("DNS retry delay must be positive and no longer than %s", maxResolverRetryDelay)
	case settings.Transmissions < 1 || settings.Transmissions > maxResolverTransmissions:
		return Settings{}, fmt.Errorf("DNS transmission count must be between 1 and %d", maxResolverTransmissions)
	case settings.MaxTTL < 0 || settings.NegativeTTL < 0:
		return Settings{}, fmt.Errorf("negative DNS cache lifetime")
	case len(settings.Servers) > maxResolverPeers:
		return Settings{}, fmt.Errorf("%w: more than %d DNS servers", ErrResolverLimit, maxResolverPeers)
	}
	settings.Servers = slices.Clone(settings.Servers)
	for i, server := range settings.Servers {
		addr := server.Addr().Unmap()
		if server.Port() == 0 || (!addr.IsGlobalUnicast() && !addr.IsLinkLocalUnicast() && !addr.IsLoopback()) {
			return Settings{}, fmt.Errorf("DNS server %d needs a unicast address and nonzero port", i+1)
		}
		normalized := netip.AddrPortFrom(addr, server.Port())
		if slices.Contains(settings.Servers[:i], normalized) {
			return Settings{}, fmt.Errorf("duplicate DNS server at position %d", i+1)
		}
		settings.Servers[i] = normalized
	}
	return settings, nil
}
