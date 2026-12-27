# Design

## Context

The SIP message owns clones, and existing transports complete a staged top Via. The endpoint already drops unmatched responses in its transaction stage. Retain the application's proxy policy and the transaction's captured response route. [RFC 3261 §§16.3, 16.4, 16.6–7 and 16.11](https://www.rfc-editor.org/rfc/rfc3261.html#section-16.3) · [RFC 6026 §§7.3 and 8.2–3](https://www.rfc-editor.org/rfc/rfc6026.html#section-7.3)

## Goals / Non-Goals

Provide independent request and response preparation and a stateful upstream submission helper. Route preprocessing, target lookup policy, response aggregation, forking policy and a proxy service remain application responsibilities. Expose the next Via for callers performing stateless proxy policy.

## Decisions

```go
type ForwardRequestOptions struct {
    Target *sip.URI
    Branch []byte
    Upstream *Transaction
}

var ErrForwardHopLimit error

func (e *Endpoint) ForwardBranch(in *ReceiveContext) ([]byte, error)
func (e *Endpoint) PrepareForwardRequest(in *ReceiveContext, options ForwardRequestOptions) (*SendContext, error)
func (e *Endpoint) PrepareForwardResponse(in *ReceiveContext) (*SendContext, *sip.ViaHeader, error)
func (e *Endpoint) SendForwardResponse(ctx context.Context, in *ReceiveContext, upstream *Transaction) (TransportSendResult, bool, error)

func (m *sip.Message) PrependViaBranch(branch []byte) error
func (m *sip.Message) RemoveTopVia() (sip.Header, bool, error)
func (m *sip.Message) SetRequestURI(target *sip.URI) error
```

Check Max-Forwards before creating a send reference. An exhausted request returns ErrForwardHopLimit. The caller can respond with 483 through Endpoint.Respond when the SIP method permits a response or can handle OPTIONS locally. Clone the request and apply the optional target, the decremented or default value and a branch-only Via. Preserve the existing request and its ordered fields. Handle grouped and compact Via names using codec operations for a logical hop.

Apply the existing secure-routing baseline to proxy retargeting. Keep the SIP or SIPS resource scheme when selecting a new target for that resource. Require secure transport and a SIPS wire target for a forwarded SIPS request after transport hooks. [RFC 5630 §5.3](https://www.rfc-editor.org/rfc/rfc5630.html#section-5.3)

Use an endpoint-stable, domain-separated SHA-256 HMAC for default branches. Use the incoming RFC 3261 branch as the primary input. A legacy Via without the cookie also incorporates the original Via, To and From tags, Call-ID, numeric CSeq and Request-URI as counted fields. Exclude the method and observed peer annotations. The branch is stable for the endpoint lifetime and one forwarding leg. Assign distinct explicit branches when the application selects distinct legs. Retain the prepared branch through the normal stateless send path. Stateful client sends use the existing transaction branch and alternate-attempt rules.

Response preparation copies the message independently, removes exactly one Via, and returns the next independently owned Via or nil for local handling. This helper performs no network submission. Stateful proxy code uses SendForwardResponse during a matched downstream response callback. It supplies the live upstream server transaction selected for that leg in ForwardRequestOptions. Capture the upstream transaction's generation during preparation after checking the original request's server key, Call-ID and sequence. Retain the fixed-size association through outgoing request attempts.

A downstream client transaction captures its actual emitted Via transport, sent-by and branch, Call-ID and CSeq as a bounded identity at admission. Use existing encode and admission guards so rejected attempts publish no identity. Check the original response before advancing its client transaction. Verify the live client and bound live upstream transaction before forwarding. Check the remaining top Via and response identity again after mutable transmit hooks. Submit through the upstream transaction's captured response route. Suppress downstream 100 and keep a response with no remaining Via local. An unusable association returns a local transaction error and sends no traffic.

## Risks / Trade-offs

- The application selects proxy routes and handles local SIP responses. Preparation cannot determine an application's forwarding policy.
- Mutable transport hooks can change an outbound Via. The stateful response guard derives identity from admitted wire and checks each newly forwarded response.
- A server transaction can retire between preparation and callback delivery. Check its exact live registration again during upstream submission and preserve ordinary transaction response ownership.
