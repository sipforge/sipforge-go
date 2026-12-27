# complete routing extraction

## Why

Route planning already lives in routing. Provider lifecycle and the prepared route edit still belong to an endpoint adapter and can operate on typed service inputs.

## What Changes

Move asynchronous location admission, ownership, cancellation and diagnostics into `routing.Locator`. Preserve the same owner mutex and condition for joint shutdown admission. Move prepared strict route state and restoration into routing. Endpoint supplies live transport checks, send ownership, registration and forwarding guards, and stable operation errors.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
