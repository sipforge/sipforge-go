# extract frame ownership

## Why

Received frame backing outlives endpoint services when a consumer retains it. Its quota and borrowing rules are independent of receive dispatch.

## What Changes

Move backing storage, shared window accounting and retained references into `internal/frame`. Preserve counted frame bytes, cursor and message borrowing, bounds, release after shutdown and duplicate-release diagnostics per ADR 0001 and sip-endpoint frame retention. Endpoint receive contexts adapt the frame reference to their read-only public view.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
