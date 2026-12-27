# Proposal

## Why

UDP transport owners need to pause SIP processing and resume on a retained or replacement socket without losing published identity or the transport's handle.

## What Changes

- Pause UDP by retaining the bound socket for scoped caller datagram I/O or by closing it.
- Restart on the retained socket, bind a new socket, or adopt a supplied bound socket.
- Serialize transitions with active reads, stop SIP sends while paused, and preserve or recompute publication according to the restart mode.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `sip-transports` adds UDP pause and restart while preserving existing transport ownership.

## Impact

Covers SIP transport handoff 13–17. This change uses the UDP registration and reader ownership from 26.
