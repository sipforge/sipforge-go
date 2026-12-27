# relocate integration tests

## Why

Experiments and public API smoke tests can run separately from the endpoint's white-box tests. Their directory names should describe the behavior they exercise.

## What Changes

Move dispatch experiments, the public transaction index benchmark and selected public logging acceptance tests into `integration` packages. Keep tests that assert private endpoint state alongside the endpoint owner. Preserve assertions, local-only traffic and benchmark workloads. Repoint coverage evidence to moved tests.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
