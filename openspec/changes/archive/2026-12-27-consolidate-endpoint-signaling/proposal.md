## Why

Several transaction and dialog files at the root still contain standalone
SIP message rules or small adapters for endpoint services. Their placement
obscures the package ownership established in changes 84 and 85.

## What Changes

- Place the remaining standalone dialog request and response rules in the
  dialog package and call transaction key and timer policy directly.
- Group the remaining endpoint adapters with the client, server, send,
  receive, and deadline code that owns their work.
- Preserve endpoint API compatibility and established SIP behavior.

## Impact

Root file organization and internal call sites change. Existing endpoint
methods, callback ordering, sender guards and resource ownership are preserved.
