package dns

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	resolverCacheEntries    = 256
	resolverCacheEntryBytes = 512 << 10
	resolverCacheBytes      = 4 << 20
	resolverCacheRecordSize = 128
)

type cacheKey struct {
	name     string // Uncompressed wire labels with ASCII letters folded.
	typ      Type
	finalDot bool
}

// wireName has already passed the uncompressed query-name encoder. Its
// length octets are at most 63 and are unaffected by folding ASCII letters.
func cacheKeyFromWire(name string, typ Type, wireName []byte) cacheKey {
	var folded [maxWireName]byte
	for i, b := range wireName {
		folded[i] = foldNameOctet(b)
	}
	// The empty decoded root and the query spelling "." are the same key.
	finalDot := name == "" || strings.HasSuffix(name, ".")
	if finalDot {
		for i := len(name) - 2; i >= 0 && name[i] == '\\'; i-- {
			finalDot = !finalDot
		}
	}
	return cacheKey{name: string(folded[:len(wireName)]), typ: typ, finalDot: finalDot}
}

// The owning resolver serializes all cache operations with its mutex. Nobody
// outside the cache edits its retained packets.
type resolverCache struct {
	entries map[cacheKey]resolverCacheEntry
	bytes   int
}

type resolverCacheEntry struct {
	packet       *Packet
	storedAt     time.Time
	expires      time.Time // Zero for a permanent manual entry.
	answerBacked bool
	bytes        int
}

func (c *resolverCache) lookup(key cacheKey, now time.Time) *Packet {
	return c.lookupEntry(key, now).packet
}

func (c *resolverCache) lookupEntry(key cacheKey, now time.Time) resolverCacheEntry {
	entry, ok := c.entries[key]
	if !ok {
		return resolverCacheEntry{}
	}
	if !entry.expires.IsZero() && !now.Before(entry.expires) {
		c.remove(key)
		return resolverCacheEntry{}
	}
	return entry
}

func (c *resolverCache) storeNetwork(key cacheKey, packet *Packet, now time.Time, settings Settings) bool {
	if settings.MaxTTL == 0 || !completeCacheResponse(packet) {
		return true
	}
	if existing, ok := c.entries[key]; ok && existing.expires.IsZero() {
		return true
	}
	code := ResponseCode(packet.Flags & 0x000f)
	if code != 0 && code != RCodeNameError {
		return true
	}
	answerBacked := code == 0 && len(packet.Answers) != 0
	ttl := settings.NegativeTTL
	if answerBacked {
		ttl = answerCacheTTL(packet.Answers, settings.MaxTTL)
	}
	if ttl <= 0 {
		return true
	}
	return c.store(key, packet, resolverCacheEntry{storedAt: now, expires: now.Add(ttl), answerBacked: answerBacked})
}

func (c *resolverCache) insert(packet *Packet, permanent bool, now time.Time, settings Settings) error {
	if !completeCacheResponse(packet) {
		return ErrInvalidPacket
	}
	var name string
	var typ Type
	var class Class
	answerBacked := len(packet.Answers) != 0
	if answerBacked {
		first := packet.Answers[0]
		name, typ, class = first.Name, first.Type, first.Class
	} else if len(packet.Questions) != 0 {
		first := packet.Questions[0]
		name, typ, class = first.Name, first.Type, first.Class
	}
	if class != ClassIN {
		return fmt.Errorf("%w: no Internet-class DNS cache key", ErrInvalidPacket)
	}
	if name == "" {
		name = "."
	}
	var wire [maxWireName]byte
	size, err := encodeQueryName(&wire, name)
	if err != nil {
		return fmt.Errorf("%w: invalid DNS cache key name", ErrInvalidPacket)
	}
	if settings.MaxTTL == 0 {
		return nil
	}
	key := cacheKeyFromWire(name, typ, wire[:size])
	entry := resolverCacheEntry{storedAt: now, answerBacked: answerBacked}
	if !permanent {
		ttl := settings.NegativeTTL
		if answerBacked {
			if len(packet.Answers) > resolverCacheEntryBytes/resolverCacheRecordSize {
				return ErrResolverLimit
			}
			ttl = answerCacheTTL(packet.Answers, settings.MaxTTL)
		}
		if ttl <= 0 {
			c.remove(key)
			return nil
		}
		entry.expires = now.Add(ttl)
	}
	if !c.store(key, packet, entry) {
		return ErrResolverLimit
	}
	return nil
}

func completeCacheResponse(packet *Packet) bool {
	const envelopeMask = FlagResponse | FlagTruncated | 0x7800
	return packet != nil && packet.Flags&envelopeMask == FlagResponse
}

func answerCacheTTL(answers []Record, limit time.Duration) time.Duration {
	for _, answer := range answers {
		limit = min(limit, time.Duration(answer.TTL)*time.Second)
		if limit == 0 {
			break
		}
	}
	return limit
}

func (c *resolverCache) store(key cacheKey, packet *Packet, entry resolverCacheEntry) bool {
	size, ok := cachePacketSize(key, packet)
	if !ok || !c.reserve(key, size) {
		return false
	}
	entry.packet = cloneCachePacket(packet)
	entry.bytes = size
	if c.entries == nil {
		c.entries = make(map[cacheKey]resolverCacheEntry)
	}
	c.remove(key)
	c.entries[key] = entry
	c.bytes += size
	return true
}

func (c *resolverCache) reserve(key cacheKey, size int) bool {
	count, bytes := len(c.entries), c.bytes
	if previous, exists := c.entries[key]; exists {
		count--
		bytes -= previous.bytes
	}
	if count < resolverCacheEntries && size <= resolverCacheBytes-bytes {
		return true
	}
	type victim struct {
		key     cacheKey
		expires time.Time
	}
	var candidates []victim
	permanentCount, permanentBytes := count, bytes
	for candidate, entry := range c.entries {
		if candidate == key || entry.expires.IsZero() {
			continue
		}
		candidates = append(candidates, victim{key: candidate, expires: entry.expires})
		permanentCount--
		permanentBytes -= entry.bytes
	}
	if permanentCount >= resolverCacheEntries || size > resolverCacheBytes-permanentBytes {
		return false
	}
	slices.SortFunc(candidates, func(a, b victim) int {
		if order := a.expires.Compare(b.expires); order != 0 {
			return order
		}
		if order := cmp.Compare(a.key.name, b.key.name); order != 0 {
			return order
		}
		if order := cmp.Compare(a.key.typ, b.key.typ); order != 0 {
			return order
		}
		if a.key.finalDot == b.key.finalDot {
			return 0
		}
		if a.key.finalDot {
			return 1
		}
		return -1
	})
	for _, candidate := range candidates {
		count--
		bytes -= c.entries[candidate.key].bytes
		c.remove(candidate.key)
		if count < resolverCacheEntries && size <= resolverCacheBytes-bytes {
			break
		}
	}
	return true
}

func (c *resolverCache) clear(keepPositive bool) {
	for key, entry := range c.entries {
		if !entry.expires.IsZero() && (!keepPositive || !entry.answerBacked) {
			c.remove(key)
		}
	}
}

func (c *resolverCache) count() int { return len(c.entries) }

func (c *resolverCache) remove(key cacheKey) {
	c.bytes -= c.entries[key].bytes
	delete(c.entries, key)
}

func cachePacketSize(key cacheKey, packet *Packet) (int, bool) {
	// These fixed charges cover packet, cache-map and slice element storage.
	const packetUnits = 256
	const questionUnits = 32
	size := packetUnits
	charge := func(n int) bool {
		if n > resolverCacheEntryBytes-size {
			return false
		}
		size += n
		return true
	}
	if !charge(len(key.name)) || len(packet.Questions) > (resolverCacheEntryBytes-size)/questionUnits {
		return 0, false
	}
	size += len(packet.Questions) * questionUnits
	for _, question := range packet.Questions {
		if !charge(len(question.Name)) {
			return 0, false
		}
	}
	for _, section := range [...][]Record{packet.Answers, packet.Authorities, packet.Additionals} {
		if len(section) > (resolverCacheEntryBytes-size)/resolverCacheRecordSize {
			return 0, false
		}
		size += len(section) * resolverCacheRecordSize
		for _, record := range section {
			if !charge(len(record.Name)) || !charge(len(record.Target)) || !charge(len(record.SRV.Target)) ||
				!charge(len(record.Address.Zone())) || !charge(len(record.RData)) {
				return 0, false
			}
		}
	}
	return size, true
}

func cloneCachePacket(packet *Packet) *Packet {
	owned := packet.Clone(0)
	// A small name in an editable Packet can be a substring of much larger
	// storage. Copy exactly the counted string to keep the retained charge.
	for i := range owned.Questions {
		owned.Questions[i].Name = strings.Clone(owned.Questions[i].Name)
	}
	for _, section := range [...][]Record{owned.Answers, owned.Authorities, owned.Additionals} {
		for i := range section {
			record := &section[i]
			record.Name = strings.Clone(record.Name)
			record.Target = strings.Clone(record.Target)
			record.SRV.Target = strings.Clone(record.SRV.Target)
		}
	}
	return owned
}
