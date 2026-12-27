## Context

The [SIP transport handoff](../../../handoff/openspec/specs/sip-transports/spec.md#L173) specifies paused UDP sending and receiving, retained-socket access, restart and publication. Change 26 provides bounded socket reader groups, prepared datagram writes, and transport references. Apply the [Go network adaptations](../../../docs/go-requirements.md#network-boundaries) without exposing native socket handles.

## Goals / Non-Goals

- Pause UDP in one of two mutually exclusive modes and report unavailable for new SIP sends.
- Resume with the same socket, a fresh bind or an adopted bound socket.
- Preserve the transport identity, family, options, event ownership and endpoint shutdown behavior across socket transitions.
- Leave TCP, TLS and client routing to their existing changes.

## Decisions

### Endpoint transition

`Transport.PauseUDP(mode UDPPauseMode) error` supports `UDPPauseRetainSocket` and `UDPPauseCloseSocket`. Start from a live active UDP transport. Callers serialize transitions and invoke them outside transport callbacks without holding locks needed by readers or direct borrowers. Under the endpoint guard, mark a transition and hold the transport before interrupting old I/O. Stop new SIP sends and read claims at the transition. Do not hold the endpoint guard while waiting for socket operations or application callbacks. A send already admitted may finish locally or be canceled. It keeps its transferred reference. A new send during a pause or transition rejects and keeps its caller reference.

The close mode retires and waits for the old registration. It leaves no bound socket accessible. The retained mode quiesces its reader group and write lane, waits for admitted reads and callbacks, then detaches the same open socket without closing it. Drain before restoring idle deadlines. Detachment gives the paused transport exclusive ownership and releases socket service capacity. Finish detachment and publication of paused state under the endpoint guard. The paused socket is never left outside endpoint shutdown ownership.

`Transport.WithPausedUDP(use func(*net.UDPConn) error) error` borrows the retained socket only during the call. The caller may perform datagram I/O and set deadlines within that scope. It must leave the socket open and must not retain its pointer or call pause, restart or endpoint close from the borrow. Restart from another goroutine stops new borrows and waits for a claimed borrow to return without holding any lock needed by that callback. Endpoint close can interrupt datagram I/O on the paused socket and waits for its admitted direct access to finish. A closed-mode pause leaves no valid socket for this scope.

### Restart

`Transport.RestartUDP(options UDPRestartOptions) error` uses the retained socket when both `Local netip.AddrPort` and `Socket *net.UDPConn` are absent. A valid local value requests a new bound socket and a nonnil socket requests attachment. These choices are mutually exclusive. Validate the original transport family and configured ingress limits. Use existing reader and write budgets for the new registration.

A nil `Published *PublishedAddress` preserves publication for a retained restart. For replacement, nil selects the actual new bind address and port. A nonnil override applies the existing publication rules. Publish the new registration, bound endpoint and publication together before readers can dispatch. Keep the same canonical transport handle and controls. Close an earlier retained socket only after a replacement is admitted. On failure keep the transport paused with its previous retained socket and publication. A supplied socket remains caller-owned until the new registration succeeds. Close a failed fresh bind acquired by this call. No successful restart can publish after endpoint closure wins.

### Socket ownership and retirement

Quiescing a UDP reader group ends read admission and wakes blocked readers through the connection deadline. Read errors caused by quiescing end the reader without closing the retained socket. A claimed receive continues through its own callback. Cancel any unclaimed write and wait for its reservation to end, then detach only when no operations remain. Reader counts and allocated slab charges return once.

Track in-flight pause, restart and paused access on the endpoint. Forced endpoint close marks admission closed, interrupts registered and detached sockets, and waits for claimed work before module teardown. An already claimed restart waits for direct access to finish before it returns the endpoint closure error. When endpoint close takes a detached socket, signal completion after the physical close. The final transport release waits for that signal outside endpoint locks before reporting destruction. Normal graceful withdrawal still honors independent retained handles. Treat active bind and publication as synchronized snapshots. Call external callbacks outside transport and endpoint locks.

## Risks / Trade-offs

- A blocked application callback can delay pause or shutdown until it returns. Replacement begins after the old callback finishes under the serialized calling contract.
- Caller deadline changes during a paused borrow are cleared when the socket returns to managed I/O.
- A paused retained socket owns its port. Replacement with a new bind still observes ordinary OS address availability.
