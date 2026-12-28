# Release procedure

SipForge uses [Go module versioning](https://go.dev/doc/modules/version-numbers)
and [Semantic Versioning](https://semver.org/). The GitHub repository is the
source of published versions. The maintainer authorizes each release.

## Select a version

For application integration before a stable API commitment, use `v0.x.y-rc.N`,
starting at `rc.1`. Increment the candidate number for corrections. After the
maintainer accepts the candidate and its integration evidence, release the
corresponding version without the prerelease suffix using the same verification
process. Release v1.0.0 only after the maintainer approves the stable public API.
Apply SemVer to subsequent releases, including Go's major-version module path
requirements for v2 and later.

All three modules currently share a release version and commit. For a selected
version `VERSION`, publish these tags:

| Module | Tag |
| --- | --- |
| `github.com/sipforge/sipforge-go` | `VERSION` |
| `github.com/sipforge/sipforge-go/logging/zap` | `logging/zap/VERSION` |
| `github.com/sipforge/sipforge-go/logging/zerolog` | `logging/zerolog/VERSION` |

## Prepare the release commit

1. Synchronize with the default branch and inspect its history, status, existing
   tags and releases. Confirm the selected version is unused in all three modules.
2. Verify applicable OpenSpec changes are accepted and archived, and check the
   documented coverage and release scope. Complete any behavior changes through
   the normal OpenSpec workflow before preparing the release.
3. Set the root requirement in both adapter `go.mod` files to `VERSION`. Keep the
   relative root replacements for repository development. Go ignores dependency
   module replacements when an external application imports an adapter.
4. Run `go mod tidy` within each module with `GOWORK=off`, review module and
   workspace checksum changes and preserve the approved Go baseline. Review
   dependencies and licenses, including newly introduced transitive dependencies.
5. Update the changelog with changes since the previous release, compatibility
   notes and known limitations. Update the README installation commands and prepare
   equivalent English GitHub release notes. Keep the module path and version
   consistent across documentation.
6. With `GOWORK=off`, run `go mod verify`, `go build ./...`, `go vet ./...`,
   `go test -count=1 -timeout=3m ./...` and
   `go test -race -count=1 -timeout=5m ./...` in all three modules. Run the CI-pinned
   lint version, check formatting, validate accepted OpenSpec specifications and
   inspect the diff. Record actual verification results.
7. Publish the release preparation commit through the repository's normal GitHub
   workflow. Wait for every CI job to succeed on the exact commit to be tagged.

## Publish and verify

Confirm the release commit and version with the authorized release scope. Create
annotated tags and push only those three tags together, using an atomic push when
supported:

```sh
git tag -a "$VERSION" "$RELEASE_COMMIT" -m "SipForge $VERSION"
git tag -a "logging/zap/$VERSION" "$RELEASE_COMMIT" -m "SipForge Zap $VERSION"
git tag -a "logging/zerolog/$VERSION" "$RELEASE_COMMIT" -m "SipForge Zerolog $VERSION"
git push --atomic origin "refs/tags/$VERSION" \
  "refs/tags/logging/zap/$VERSION" "refs/tags/logging/zerolog/$VERSION"
```

From temporary external modules, set `GOWORK=off`, use the public Go proxy and
checksum database, and run `go get` for each module at the explicit released
version. Build and run a minimal endpoint client in three separate projects, one
using the core alone and one for each adapter. Check that the selected versions
match the release and that the core-only module graph excludes the optional
logger and trace dependencies. Check that each adapter emits its structured
logging output. Retry transient proxy propagation errors within a bounded wait.

Use separate empty module caches for the initial installation checks. Also
check adding each adapter after installing the core in a client. If Go reports
that the cached core module does not contain the adapter package, run
`go mod download <adapter-module>@VERSION` before retrying `go get` for that
adapter. Verify this sequence and document it in the installation instructions
and release notes when required.

Create a single GitHub Release on the root tag after external installation passes.
Mark candidates as prereleases and stable releases as normal releases. Include
the changelog entry, installation commands for all three modules, known limitations
and verification evidence. GitHub generates the source ZIP and TAR.GZ archives.
Distribute the library through Go Modules.

Request or check documentation for each module at `pkg.go.dev` with its exact
version. Indexing can lag behind module publication. Report pending indexing
separately from successful installation.

After publication, verify the GitHub Release, all tag targets, and module download
results. Never move or reuse a published tag. If a candidate fails an external
installation or behavior check, publish a corrected candidate with an incremented
number and record the reason. Use a new SemVer version for corrections to a stable
release. Report the release URL, commit, tag names, CI and smoke-test results.
