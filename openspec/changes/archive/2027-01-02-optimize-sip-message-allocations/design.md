# Design

## Context

The server UDP stateless allocation profile attributed 13.54% of flat allocated
bytes to `Message.AppendHeader` and 13.30% to `collectResponseFields`. The
client TCP profile showed 10.33% flat allocation in `AppendHeader`. Preserve
[ADR 0001](../../../../docs/adr/0001-shared-buffers.md) and accepted endpoint and
message-envelope contracts. Relevant handoff: [sip-endpoint](../../../../handoff/openspec/specs/sip-endpoint/spec.md)
23–29, [sip-message-envelope](../../../../handoff/openspec/specs/sip-message-envelope/spec.md)
9–13, 20, 24–26, 35–38, and the typed [sip-header-fields](../../../../handoff/openspec/specs/sip-header-fields/spec.md)
requirements for independent copies and ordered fields.

## Goals / Non-Goals

Reduce allocation count and allocated bytes in common endpoint request and
response preparation and demonstrate the difference with component benchmarks
and representative matched SIP exchange profiles. Preserve mutable storage
independence, row order, grouping, exact raw header names and values, validation
errors, generated tag identity, callback and lifecycle semantics. No public API
additions, unsafe operations, new pooling, parser changes, quota changes,
security decisions or protocol behavior changes.

## Decisions

Remove the temporary list of wide header values from response validation.
Retain the To row and its original row index and the identity fields needed for
stable tags. After complete validation, copy selected rows in source order using
`AppendHeader`, substituting the prepared To row. Share the selection rules for
Via, From, To, Call-ID, CSeq, Record-Route and Timestamp on 100 Trying. The dialog
and CANCEL callers use the retained To row directly. Preserve the existing
validation and error precedence.

Grow ordered header storage toward eight rows when the third row is appended
to a full two-row allocation, with normal growth elsewhere. The private
capacity probe selected this policy to retain the cost of zero through two rows
while reducing growth in ordinary messages with five to seven rows. Keep
parsing scratch storage reuse and the zero-header fast path. Reduce redundant
header name and value copy allocations by storing nonempty spans in one owned
allocation when it is safe, with disjoint clipped slices, preserving nil and
empty semantics. Retain all typed metadata cloning and independence. Avoid
sharing caller-owned storage or changing public methods.

Use the unchanged preparation benchmarks and the archived driver with a pinned
peer and the UDP-optimized executable as immediate control. Record ordinary
and profiled runs separately, along with full build identities and observed
limits. Compare the same selected role and workload, with both launch and
completion accounting. Existing error logging, redaction and ownership
boundaries remain in force.

## Risks / Trade-offs

A second bounded scan trades row allocation for CPU. Prove order and exact
serialization with multiple routing rows, compact names, mixed generic rows,
100 Trying, existing tags and scratch reuse. Row preallocation trades extra
capacity in small messages for less growth in normal SIP messages. Do not
allocate a full header-capacity profile up front. Avoid aliases between
independent clones, even when original name and value overlap.
