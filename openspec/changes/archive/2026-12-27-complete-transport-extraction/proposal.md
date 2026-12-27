# complete transport extraction

## Why

The endpoint currently serializes physical transport state with SIP admission. Move the state transitions behind transport-owned models while keeping admission and callback dispatch in the assembly.

## What Changes

Move stream connection and terminal publication state, loop delivery claims, and live UDP binding ownership into `transport`. Use the shared endpoint lock for cross-service admission and generation checks. Keep owner callbacks, transport I/O holds and deadline scheduling in endpoint adapters. Preserve shutdown, callback order, inline delivery and UDP socket generations.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
