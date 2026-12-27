## Context

The source requirements are the lifecycle, matching, retransmission, timeout,
termination and shutdown requirements in
`handoff/openspec/specs/sip-non-invite-transactions/spec.md` and
`handoff/openspec/specs/sip-invite-transactions/spec.md`. This is roadmap
change 84 and follows the key and timer policy extraction.

## Decisions

1. The endpoint serializes the live domain registry with its current mutex.
   Registration and cross-domain admission continue to share that mutex.
   The registry maintains wire identity, merged insertion order and byte
   charges. Endpoint resource holds retain their existing lifetimes.
2. Each record delegates its observed phase and status, pending work,
   conditional retirement priority and timer generation to the transaction
   package. The endpoint supplies its scheduler and stays responsible for
   releasing holds, invoking owners and delivering diagnostics.
3. Protocol deadline decisions use the record's running clocks and the
   existing timer snapshot. Endpoint callbacks perform transport work and
   SIP/dialog actions at the same points as before. Logs remain batched until
   the event lane is released, including synchronously nested work.

## Verification

Run the transaction package tests and endpoint transaction, forwarding, INVITE,
CANCEL and dialog integration tests. Run full ordinary and race suites,
vet, build and strict OpenSpec validation.
