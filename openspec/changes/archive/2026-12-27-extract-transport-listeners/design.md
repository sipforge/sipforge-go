## Decisions

Public listener values own immutable address metadata and the native accept
lifetime. TCP activation stays inside the existing endpoint admission
section. TLS bind remains outside that section with the existing work hold.
The endpoint retains private factory records for selection and accepted SIP
stream publication.

The listener invokes private owner hooks for factory withdrawal, diagnostics
and release of the existing stream work hold. These hooks preserve the order
of closure and run on the same paths as before. TLS capacity retries use the
same interval and cancellation conditions. Raw acceptance and handling of
the result keep the existing callback ordering. The endpoint remains the
owner of SIP connection and application failure callbacks.

## Verification

Run listener close, independent connection, TLS acceptance and capacity
checks, including normal, race and targeted FIPS-mode local tests. Compile a
caller that assigns endpoint-created listeners to transport package types.
Separate review was waived.
