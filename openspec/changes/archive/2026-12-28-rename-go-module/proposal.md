## Why

SipForge will host independent implementations of its shared handoff in separate repositories. Give the Go implementation its own repository and module identity before tagged releases are introduced.

## What Changes

- Rename the existing GitHub repository to `sipforge/sipforge-go` and update its local remote.
- **BREAKING** Replace the root and optional logging adapter module paths with the new repository prefix, including all imports, examples and local replacements.
- Retain the package names, exported identifiers, protocol behavior, module boundaries and dependency versions.
- Update the current architecture and usage documentation and remove the Codex workflow and role table from the README. Preserve the handoff and archived OpenSpec records.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. The change concerns repository and Go module identity; the accepted functional requirements remain applicable.

## Impact

All Go consumers must use the new module paths. All three modules and their existing CI jobs are affected. The maintainer approved the repository name, the local directory name and publication through a pull request.
