## Context

ADR 0004 gives the domain packages their SIP state and wire behavior. Endpoint
methods on live handles compose shared locks, resource holds and transport.
This follow-up covers the already accepted dialog and transaction specifications.

## Decisions

1. Put checked ACK identity and envelope, redirect preparation, target refresh
   checks and captured INVITE response assembly next to the dialog state.
   The endpoint keeps ownership of send handles and transport snapshots.
2. Remove thin local transaction key and timer policy functions. Prepare a
   fresh branch in the endpoint only when the domain client identity requests
   it. Keep the public receive context and endpoint timer methods.
3. Group endpoint-only methods by their admission and lifetime boundary.
   Leave the existing critical sections, call ordering and deferred release
   in the endpoint. Keep white-box integration tests with their subjects'
   owning package.
4. Keep accepted requirement text. Validate through existing ACK, INVITE,
   dialog, CANCEL, and transport integration suites plus focused standalone
   checks for the relocated wire behavior.

## Traceability

- `handoff/openspec/specs/sip-dialogs/spec.md`: successful INVITE dialog
  ACK, response routing, remote target refresh, usage and sequence handling.
- `handoff/openspec/specs/sip-invite-transactions/spec.md`: INVITE failure ACK,
  transaction ACK credentials, and server response dispatch.
- `handoff/openspec/specs/sip-invite-sessions/spec.md`: redirect attempt
  handling, captured response preparation and success ACK replay.
- `handoff/openspec/specs/sip-non-invite-transactions/spec.md`: transaction
  matching, merged lookups and timer profiles.
