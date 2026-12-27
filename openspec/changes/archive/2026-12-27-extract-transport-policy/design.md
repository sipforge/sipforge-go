## Decisions

Split transport extraction into separate changes for policy and live handle
ownership. Move TLS caller options, UDP preparation, stream framing and the
detached TLS snapshot first. The endpoint uses the same socket manager and
verification policies as before. Root aliases preserve currently integrated
callers. UDP restart preparation identifies fresh socket ownership before
the endpoint commits a replacement binding. Failure leaves supplied or
retained sockets with their existing owners.

The frame scanner owns incremental extent state. The stream reader keeps
its buffer quota, held segment lifetime, deadlines and callback delivery.
Endpoint admission remains the owner of lifecycle diagnostics under ADR 0003.

## Verification

Run the endpoint UDP restart, TCP stream and TLS policy and lifecycle cases.
Verify standalone framing, package dependencies and external transport API
usage. Run ordinary and race tests. Separate review was waived.
