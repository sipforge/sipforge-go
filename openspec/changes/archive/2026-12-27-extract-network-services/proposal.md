# extract network services

## Why

Network address manipulation and platform lookup have their own acceptance tests and can live below endpoint orchestration.

## What Changes

Move address handling, family values and host lookup into `internal/network`. Transport continues to expose address family values. Preserve cancellation and diagnostics through the shared owned error representation. Retain the network-addresses acceptance behavior, including counted output, scoped IPv6 and caller-owned results.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
