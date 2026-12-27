# extract signaling package

## Why

Stateful and stateless sends share delivery results, candidate handling and context ownership. The endpoint should supply transport, transaction and application callbacks to this policy.

## What Changes

Move candidate traversal, UDP promotion, stateful failover and owned send context operations into `signaling`. Move standalone Via construction and response candidate selection. Preserve inline and pending results, first failure and alternate order, one-shot body handling and lane handoff. Endpoint retains resource admission and SIP I/O.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
