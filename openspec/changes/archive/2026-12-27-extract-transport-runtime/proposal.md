# extract transport runtime

## Why

The endpoint assembly still owns the live transport index and stream send lane. Their ordering and claim rules belong to the transport service.

## What Changes

Move the native transport registry and stream send queue into `transport`. Retain the endpoint lock as the serialization point for registration admission and sending. Preserve oldest eligible UDP selection, stream reuse order, one active write lane, cancellation, terminal draining and lifecycle callbacks. Endpoint adapts its concrete message and resource holds.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
