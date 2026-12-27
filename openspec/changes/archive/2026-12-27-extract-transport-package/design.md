## Decisions

The UDP binding owns the active registration, generation, paused socket,
borrow claim and physical-close handoff. Its operations run under the
existing endpoint mutex. The endpoint still grants operation holds and
coordinates shared work counters, admission and shutdown.

The stream input owns read, framing, buffer replacement, deadlines and
scratch. Narrow endpoint operations provide quota, pinned segment access,
delivery and lifecycle diagnostics. Preserve the order of charge before
copy, retirement after copy, and publication outside endpoint locks.
No new background service, lock or log backend is introduced.

The endpoint's public Transport remains the SIP send and lifetime
boundary. Listener handles, configured policy and native ingress are
owned by the transport packages. Transaction and dialog extraction can
reuse this boundary while their send references move.

## Verification

Run the existing UDP restart and stream framing suites, including held frames,
same-binding retry, blocked diagnostic and shutdown conditions. Run ordinary
and race tests and validate OpenSpec. Separate review was waived.
