package dns

import (
	"slices"
	"time"
)

func (entry resolverCacheEntry) packetForQuery(now time.Time, servicePacket bool) *Packet {
	if !servicePacket || entry.expires.IsZero() {
		return entry.packet
	}
	age := max(0, now.Sub(entry.storedAt))
	var expired map[additionalAddressSet]struct{}
	for _, record := range entry.packet.Additionals {
		if isAdditionalAddress(record) && age >= time.Duration(record.TTL)*time.Second {
			if expired == nil {
				expired = make(map[additionalAddressSet]struct{})
			}
			expired[additionalAddressKey(record)] = struct{}{}
		}
	}
	if len(expired) == 0 {
		return entry.packet
	}
	view := *entry.packet
	view.Additionals = slices.DeleteFunc(slices.Clone(view.Additionals), func(record Record) bool {
		if !isAdditionalAddress(record) {
			return false
		}
		_, remove := expired[additionalAddressKey(record)]
		return remove
	})
	return &view
}

type additionalAddressSet struct {
	owner string
	typ   Type
}

func isAdditionalAddress(record Record) bool {
	return record.Class == ClassIN && (record.Type == TypeA || record.Type == TypeAAAA)
}

func additionalAddressKey(record Record) additionalAddressSet {
	name := []byte(record.Name)
	for i, b := range name {
		name[i] = foldNameOctet(b)
	}
	return additionalAddressSet{owner: string(name), typ: record.Type}
}
