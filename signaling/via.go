package signaling

import (
	"fmt"
	"net/netip"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
	"github.com/sipforge/sipforge-go/transport"
)

// WriteRequestVia replaces the top Via with the selected transport's
// published identity. An empty branch selects a new transaction branch.
// UDP adds a bare rport unless disableRPort is true.
func WriteRequestVia(message *sip.Message, info transport.Info, published transport.PublishedAddress, disableRPort bool, branch []byte) error {
	if published.Host == "" || published.Port == 0 || info.Protocol == "" {
		return fmt.Errorf("%w: transport has no published Via sent-by", routing.ErrUnsuitableTransport)
	}
	value := append([]byte("SIP/2.0/"), info.Protocol...)
	value = append(value, ' ')
	if ip, err := netip.ParseAddr(published.Host); err == nil && ip.Is6() {
		value = append(value, '[')
		value = ip.WithZone("").AppendTo(value)
		value = append(value, ']')
	} else {
		value = append(value, published.Host...)
	}
	value = strconv.AppendUint(append(value, ':'), uint64(published.Port), 10)
	value = append(value, ";branch="...)
	if len(branch) == 0 {
		value = append(value, transaction.BranchCookie...)
		value = append(value, requestfields.NewIdentifier()...)
	} else {
		value = append(value, branch...)
	}
	if info.Protocol == "UDP" && !disableRPort {
		value = append(value, ";rport"...)
	}
	via, err := requestfields.Parse([]byte("Via"), value)
	if err != nil {
		return requestfields.HeaderError("Via", err)
	}
	return message.ReplaceTopVia(via)
}
