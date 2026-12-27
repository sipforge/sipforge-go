## Decisions

`transport` defines the transport kind, properties and address family
used in descriptors. `routing` imports `sip` and this metadata package,
which can be used without opening a socket. Selection accepts a transport
kind and derives its canonical properties. `routing.Target` preserves
the destination and reference host separately.

Domain selection works on SIP messages with read-only operations.
Inspection chooses the current first Route and applies TLS preference.
Planning also computes strict or hidden first-Route handling, recalculates
secure routing for the emitted message and checks the TTL profile.
Endpoint preparation validates the selected live transport and applies
the planned mutation using the current SIP codec helpers. It keeps the
restoration token and the forwarding fingerprint on the send state.

Response planning derives the fallback target from typed Via with the
existing stream and datagram precedence. The endpoint still chooses the
observed peer under its lock and owns the receive binding. DNS lookup
policy moves separately in 81b, leaving resolver admission and diagnostic
ownership stable in this change.

## Verification

Run the standalone planning checks and existing end-to-end route,
transport, forwarding, DNS and authentication retry scenarios. Verify
that the routing import graph excludes the endpoint. The maintainer
waived separate review for this behavior-preserving refactor.
