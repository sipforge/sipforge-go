# extract forwarding package

## Why

The byte projection and response matching rules for forwarding can operate on SIP messages independently of live endpoint and transaction handles.

## What Changes

Move request planning, Via branch derivation, response projection and wire correlation into `forwarding`. Preserve Max-Forwards, SIPS constraints, grouping and branch derivation byte for byte. Endpoint retains the local secret, validates the upstream registration and binds both legs under its existing admission and event lane.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
