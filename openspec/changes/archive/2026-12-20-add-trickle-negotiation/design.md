# Design

## Context

The invite usage owns branch selection and exact INVITE transaction lifetimes. Applications already supply full ICE SDP and retain media policy. SIP option advertisement, Recv-Info willingness and SDP capability describe separate parts of Trickle ICE participation.

## Goals / Non-Goals

Implement local policy, on-wire negotiation, full initial SDP preparation and per-direction package willingness. Packaged INFO delivery and ICE connectivity are outside this change.

## Decisions

### Application surface

```go
type TrickleICEPolicy uint8 // TrickleICEDisabled, TrickleICESupported, TrickleICERequired
type TrickleICEMode uint8   // TrickleICEHalf, TrickleICEFull
type InfoPackageSet struct {
    Present bool
    Packages []string
}
type TrickleInfo struct {
    Policy TrickleICEPolicy
    PeerSupport sipforge.CapabilitySupport
    LocalRecvInfo, PeerRecvInfo InfoPackageSet
    Consistent bool
}
// SessionOptions.TrickleICE, VerifyOptions.TrickleICE TrickleICEPolicy
// SessionOptions.RecvInfo []string
func (s *Service) AdvertiseTrickleICE() error
func (s *Session) SetRecvInfo(packages []string) error
func (s *Session) TrickleInfo() TrickleInfo
func (s *Session) TrickleInfoFor(key sipforge.DialogKey) (TrickleInfo, bool)
func PrepareTrickleICE(description *sdp.SessionDescription, mode TrickleICEMode) (*sdp.SessionDescription, error)
```

Local support opts into processing a peer's required option. Explicit endpoint advertisement puts Supported trickle-ice on INVITE and OPTIONS requests and responses. A required session opts into that advertisement for its outgoing INVITE exchanges and puts trickle-ice in Require. A local policy declaring support alone has no effect on endpoint advertisement or package willingness. The ordinary unsupported extension path can prepare 420 with Unsupported trickle-ice. Peer support uses actual SIP option evidence, independently of SDP and Allow INFO. [RFC 8840 §§4, 5 and 10.6](https://www.rfc-editor.org/rfc/rfc8840.html#section-4)

### Full description

Prepare an independent Pion clone. Require a unique MID for each media section and add trickle to session ice-options while preserving existing tokens, candidates and end markers. Half trickle is the default choice when peer support is unknown. Its complete initial set comes from the application and each active ICE section needs a candidate. Full trickle can begin before candidates are available when the application knows or requires peer support. Use media port 9 and omit the media rtcp attribute on an active ICE section awaiting its first candidate. Preserve supplied connection data, MID, RTCP multiplexing, credentials and unrelated SDP. These placeholders alone carry no mismatch indication. [RFC 8840 §§4.1 and 6](https://www.rfc-editor.org/rfc/rfc8840.html#section-4.1)

### Directional Recv-Info

A nil local set omits the option on a prepared request. A present empty set sends an empty field and explicitly withdraws willingness. Names are SIP tokens compared case-sensitively. Combine repeated rows into one canonical set for comparison and keep absence distinct. Optional generic parameters do not change package-name identity. Applications edit future choices with SetRecvInfo while prepared requests retain their selected wire set. The result and query own their package slices.

An initial or in-dialog recipient of a present Recv-Info set prepares its own independent set on reliable 18x and 2xx. With no willing package, use an empty field. Ordinary provisional responses can carry the same set. Use one snapshot per exchange and omit Recv-Info from ordinary responses when the request omitted it. Peer evidence from a response is scoped to the exact branch and exchange. Missing mandatory fields or conflicting sets mark that exchange's evidence inconsistent. Existing PRACK and ACK obligations still apply, and a duplicate final cannot overwrite the selected result.

Stage both directions on the exact in-dialog INVITE. A successfully received or transmitted first 2xx applies each present set. Omitted re-INVITE fields leave prior willingness in force. Non-success or rejected sends discard the staged values. Track the success time of each directional set, peer capability and exchange consistency independently so a later omission cannot discard an earlier disclosure whose write confirmation arrives late. Use the exact INVITE successful-write observer when admission can precede a stream write. Initial provisional records remain bounded by branch count and total stored bytes and live with the originating attempt. Disposed early dialogs cease exposing their willingness. The selected branch retains its negotiated snapshot after the initial transaction. [RFC 6086 §§5.2.2–4 and 7.2](https://www.rfc-editor.org/rfc/rfc6086.html#section-5.2)

## Risks / Trade-offs

- Reliable progress and final responses can arrive on different branches. Case-sensitive package sets must be compared within the exact exchange.
- Old or contradictory response evidence cannot replace committed willingness. Preserve the SIP transaction lifecycle and expose the negotiation state separately.
- A prepared full description can exceed the normal UDP request size. Existing routing and transport limits determine admission.
