## Decisions

Client configuration, parent delegation and credential updates use
`auth.DigestClient`. A `SendContext` owns the endpoint preparation operations.
It supplies the stale-renewal counter and the strict-route operations to
the auth package, and retains an additional reference on successful renewal.
A deferred decision captures that same package client and the original send
identity. The endpoint continuation retains control of CSeq increment and
submission. Publication, subscription and registration keep their existing
sending-owner behavior.

This change migrates consumers and documents the endpoint methods as the
replacement for the previous root client methods. Remove temporary root
entry points after the endpoint package refactor in change 86. Server
verification retains the receive-context adapter while endpoint ingress
and ownership are reorganized.

## Verification

Run the existing credential delegation, refresh, terminal ordering,
continuation and real REGISTER/PUBLISH/SUBSCRIBE wire scenarios. Check the
public consumer options and continuation handler types with the existing
external test packages and add a focused regression if needed.
