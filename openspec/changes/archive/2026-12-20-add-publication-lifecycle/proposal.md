# Publication lifecycle

## Why

Publication callers need to serialize changes to the same event state while the compositor rotates its opaque condition. Short grants and authentication challenges also require the library to carry one publication operation across multiple native events.

## What Changes

- Admit PUBLISH immediately or into a bounded FIFO enabled by default, with a creation-time option for busy refusal.
- Preserve submission ownership and report accepted outcomes with caller correlation, peer reason, response and an optional renewal interval.
- Maintain publication leases when requested, cancel local renewal at preparation and close boundaries, and let the caller decide how to recover from 423.
- Continue usable Digest challenges through fresh native transactions while preserving the original PUBLISH operation.

## Capabilities

### Modified Capabilities

- `sip-event-publication` adds queued dispatch, completion, renewal, close and authentication continuation.

## Impact

The event publication client gains submission outcomes, renewal control and an associated Digest session. It uses the existing non-INVITE and Digest services and the endpoint's bounded scheduler. The existing SendPublish entry point continues to return one submission error. Handoff publication requirements 22–36 and the deferred scenarios from 9, 13, 20 and 21 define acceptance.
