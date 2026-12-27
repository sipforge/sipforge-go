## Context

Changes 79 through 85 separated domain ownership. Change 80b scheduled
the deprecated root Digest client entry points for removal here.

## Decisions

1. Construct client credentials through `auth`. SendContext methods bind
   prepared messages to the existing auth work state. The endpoint Digest
   server adapter supplies a borrowed ReceiveContext to credential lookup.
2. Use the routing and transport functions directly. Keep request and
   response forwarding at the endpoint's send and receive boundaries.
3. Share counted field validation and request identifiers through internal
   request helpers. Registration uses transaction and transport wire types
   directly and keeps a narrow endpoint capability for scheduler, admission,
   draft ownership and pinned transport access.
4. Verify the migration from an external-package caller. Preserve the
   accepted retry, endpoint error, protocol and retirement behavior.

## Verification

Run the external migration example, registration and auth integrations,
and request and response forwarding. Run ordinary and race suites,
vet, build and strict OpenSpec validation.
