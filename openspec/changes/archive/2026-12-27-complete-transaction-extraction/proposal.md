# complete transaction extraction

## Why

The transaction package owns deadlines, identity and lane state. The remaining endpoint adapters still decide client response transitions, server validation and CANCEL state.

## What Changes

Move INVITE client response classification and server admission gates, server response wire validation, and server CANCEL reservation and claim state into `transaction`. Keep endpoint registration, effect order, dialog association, logger, transport and timer ownership at the assembly boundary.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
