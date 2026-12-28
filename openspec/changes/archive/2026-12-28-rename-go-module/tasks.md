## 1. Module identity

- [x] 1.1 Migrate the root and adapter module declarations, requirements, replacements and imports. Verify module resolution in all three modules.
- [x] 1.2 Update the README, architecture and logging ADR. Verify the old import path is absent outside the historical record and the handoff is unchanged.

## 2. Verification

- [x] 2.1 Verify formatting, module checksums, builds, vet, tests and race tests for all three modules with the workspace disabled. Verify active workspace module resolution.
- [x] 2.2 Review the diff independently, record coverage and roadmap status, and validate the change and accepted OpenSpec specs.

## Workflow follow-up

- Rename the GitHub repository, update the local remote and move the checkout to the approved directory.
- Publish the review branch and check CI for the pull request.
- Archive after maintainer approval.
