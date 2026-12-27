# extract endpoint composition

## Why

Endpoint now composes domain services through the dedicated endpoint package. Group configuration, module lifecycle and message dispatch by their responsibility so the assembly is easy to navigate.

## What Changes

Finalize endpoint composition layout. Place configuration defaults and limit checks together, isolate endpoint errors, and remove redundant endpoint filename prefixes from configuration, modules, dispatch, timers, request and response methods and matching tests. Preserve public handles, initialization order, cleanup and callbacks.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
