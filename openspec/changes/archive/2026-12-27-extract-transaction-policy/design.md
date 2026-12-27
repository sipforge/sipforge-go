## Decisions

The new package owns key normalization, Via and CSeq interpretation and
timer profiles. Keys stay comparable and carry owned identity text. The
endpoint keeps the allocation charge and original branch spelling alongside
the key for wire projection and diagnostic use. Request and response
admission, merge accounting and timer lane ownership remain at the endpoint.

Use the same strict singleton checks, compact names, accepted branch cookie,
method spelling and default transport ports. Timer configuration still
applies atomically only to newly admitted transactions. No timeout or
matching rule changes.

## Verification

Run independent package keys and profile tests as well as root identity,
merged request, non-INVITE and INVITE timer and ACK scenarios. Run ordinary
and race tests and strict OpenSpec validation. Separate review was waived.
