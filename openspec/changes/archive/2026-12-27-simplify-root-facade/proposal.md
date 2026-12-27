# simplify root facade

## Why

The root package is an entry point for the endpoint and a compatibility surface for domain types. Domain aliases can point directly at the packages that own them.

## What Changes

Point compatibility aliases directly to the applicable domain types, constants and error values. Retain the root endpoint constructor, configured root logging SPI and existing names. Document canonical import paths and demonstrate that mixed root, endpoint and domain use compiles.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
