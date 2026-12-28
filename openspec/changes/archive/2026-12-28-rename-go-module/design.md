## Context

The Go implementation has a root module and two nested logging adapter modules. The workspace uses relative directory paths. The adapters also have local root-module replacements when the workspace is disabled. The repository has no Git tags at the start of this change.

## Decisions

- Use `github.com/sipforge/sipforge-go` as the root module and the same prefix for `logging/zap` and `logging/zerolog`. The explicit implementation name provides recognizable names across future language repositories.
- Preserve package declarations and exported names, including the root `sipforge` package. Change import strings and module directives together so internal package visibility and the adapter type identities remain consistent.
- Keep dependency versions, the Go baseline and relative workspace and replacement directories. Verify each module with `GOWORK=off`, as CI does, and check workspace resolution as well.
- Keep the existing GitHub repository identity and history by renaming it in place. Update the local clone's remote and move its directory to `sipforge-go`. Publish the source changes in a single review branch.

## Risks / Trade-offs

The new module paths require consumers to update imports. GitHub redirects support existing clone URLs, but consumers must use the new module identity. During migration, the existing main branch retains its previous module paths until the pull request is merged.

## Migration Plan

Apply the module-path changes atomically in the review branch, run all module checks and validate OpenSpec. Rename the GitHub repository and update the local remote, then publish the tested branch and verify CI. Keep the change review-ready until the maintainer approves archiving.
