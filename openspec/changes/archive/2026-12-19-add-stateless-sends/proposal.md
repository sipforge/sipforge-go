# Proposal

## Why

Endpoints can prepare SIP messages, select routes and locate socket candidates. An application still has to connect those operations to the transport and manage retries, callback timing and message ownership.

## What Changes

- Submit stateless SIP requests with route preparation, next-hop location and a Via for each chosen transport.
- Submit prepared responses from a live receive route and provide a combined prepare-and-send operation.
- Send counted raw bytes to explicit network peers and through SIP URI location.
- Distinguish admission, inline completion and pending completion. Keep fallback conditional on the structured request callback.
- Reuse existing socket, encoding and queue limits for each network attempt and bound outstanding stateless operations.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-endpoint` gains stateless request and response delivery, counted raw delivery and the associated completion and ownership rules.

## Impact

The change adds endpoint submission methods and their options and completion values. It maps SIP endpoint requirements 30–40. It uses existing message, routing, location and transport implementations. Transactions and their retransmission timers belong to subsequent changes.
