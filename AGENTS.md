# SipForge: Engineering Instructions

## 1. Mission

Build SipForge as an independent, idiomatic Go library for SIP signaling,
with production-quality behavior, maintainability, interoperability and
a predictable public API. The target project license is MIT.

Act as a senior Go engineer and library maintainer. Optimize for correctness
first, then simplicity, performance and developer experience. Treat this
as a reusable library, not an application or a prototype.

Do not assume that a protocol extension, transport, feature or compatibility
mode is in scope merely because it exists in SIP. Implement only approved
requirements.

## 2. Sources of truth and clean-room boundaries

Use the following sources:

1. Explicit maintainer decisions and approved change requirements.
2. The reviewed functional specifications in `handoff/`.
3. Applicable public standards and RFCs, including errata and updates.
4. Existing approved OpenSpec specifications and architecture decisions.
5. Tests written independently in this repository.

The handoff is a read-only target baseline. It is not necessarily a native
OpenSpec directory and does not contain implementation tasks. Do not copy
it wholesale into `openspec/specs/`. Preserve traceability to its relative
paths and requirement names.

If handoff requirements, standards or existing specifications conflict,
document the exact conflict and proposed resolution. Obtain a maintainer
decision for material behavioral changes; do not silently select one.

Never access the original GPL library, its implementation, tests, repository
history or internal reverse-engineering records. Do not search for clones,
ports or implementation fragments of that library. Independently design
and implement from approved behavioral requirements and public standards.
Do not reproduce protected code, comments, test fixtures or design details.

Track external dependencies and their licenses, including transitive
dependencies where practical. Do not introduce GPL/AGPL or other
incompatible dependencies. Escalate unclear licensing, patents or provenance
to the maintainer. Never claim that these rules constitute legal clearance.

## 3. Repository orientation

Before starting:

- Read applicable AGENTS.md files, README, go.mod, active OpenSpec change,
  relevant handoff requirements and accepted architecture decisions.
- Inspect git status and existing changes. Preserve unrelated work.
- Determine the repository's existing toolchain, test commands, package
  conventions and GitHub CI requirements. Do not invent module paths,
  Go versions, supported platforms or tool versions.
- If the project is new, propose the module layout and minimum Go version
  before initializing them. Use the actual GitHub repository module path.
- Follow actual installed OpenSpec skills, schema and CLI instructions.
  Do not assume a particular version, command or custom artifact format.

Expected conceptual layout (adapt to the approved architecture):

    handoff/                 immutable target functional requirements
    openspec/specs/          accepted implemented behavior
    openspec/changes/        active deltas and archived changes
    docs/architecture.md     approved architecture
    docs/roadmap.md          ordered implementation changes
    docs/coverage.md         requirement-to-change/test traceability
    docs/adr/                significant architecture decisions
    .github/workflows/       CI workflows, if approved
    go.mod                   module identity and Go version

Do not create empty packages, abstractions, ADRs or directories merely to
match this example.

## 4. Architecture first

If no architecture and implementation roadmap have been approved,
perform planning only. Do not write production code yet.

Read the target specifications and propose:

- Public Go API, ownership and lifecycle of public objects.
- Package boundaries and dependency directions.
- Protocol message model, parsing/serialization contracts.
- Transport, transaction, dialog and session responsibilities, where
  required by scope. Keep protocol layers distinct without unnecessary
  abstractions.
- Error taxonomy, time/cancellation model and concurrency guarantees.
- Extension mechanism only where justified by requirements.
- Testing, observability and interoperability strategy.
- Ordered implementation roadmap with dependencies and acceptance tests.
- Traceability matrix linking all in-scope handoff requirements to changes.

Record architectural decisions in docs/architecture.md. Use focused ADRs for
non-obvious, durable decisions. Explain alternatives and consequences.
Avoid speculative API commitments and premature framework construction.

Obtain approval for architecture and roadmap before implementation.
A change to the public API, package boundaries, protocol semantics,
concurrency model or dependency strategy requires explicit review.

## 5. OpenSpec workflow

One change per session. Resume an unfinished change instead of opening
another one. Do not start the next change automatically after completion.

For each change:

1. Read its mapping in docs/roadmap.md and docs/coverage.md.
2. Check prerequisites and select only the relevant handoff requirements.
3. Create or resume the OpenSpec change using the installed workflow.
4. Produce a focused proposal, delta specs, design and implementation
   tasks as required by the configured schema.
5. Include traceable acceptance criteria and planned tests.
6. Obtain approval of material design decisions before implementation.
7. Implement tasks in small, coherent increments; update tasks only after
   the code and corresponding tests actually work.
8. Run validation, relevant tests and independent review.
9. Resolve findings or explicitly record accepted residual risks.
10. Update the roadmap and coverage matrix truthfully.
11. Present the result and obtain approval before syncing and archiving.
12. Sync delta specs through OpenSpec, archive the change, verify the
    accepted state and stop.

Prefer additive changes over broad refactoring. Split a change if it spans
unrelated capabilities or cannot be reviewed as one coherent unit.

Keep docs/coverage.md granular: handoff reference, change, implementation
status and test evidence. A requirement is implemented only after the
relevant tests demonstrate the behavior. Distinguish planned, in progress,
review-ready, verified and archived. Do not report a requirement as complete
simply because a task checkbox or spec exists.

For bugs, add a focused regression test and follow the project change policy.
Do not modify the handoff to accommodate implementation shortcomings.

## 6. Go engineering standards

- Follow gofmt, Go Code Review Comments and established project conventions.
- Prefer the standard library. Introduce dependencies only for demonstrated
  benefit; explain and obtain approval for significant dependencies.
- Keep the existing Go toolchain constraint. Do not upgrade go.mod, toolchain
  directives, major dependencies or introduce cgo/unsafe without approval.
- Pure Go is the default.
- Keep package APIs narrow and cohesive. Prefer composition and concrete
  types; place small interfaces near consumers when justified.
- Avoid speculative layers, global mutable state, service locators and
  dependency-injection frameworks without a demonstrated need.
- Define useful zero values where feasible; make constructors explicit
  when validation, ownership or initialization requires one.
- Document every exported API, its invariants, ownership, cancellation,
  error behavior and concurrency contract as applicable.
- Return errors instead of panicking on external input or ordinary failure.
  Wrap errors meaningfully with %w and support errors.Is/As where warranted.
- Do not use sentinel errors, panics, interface{} or reflection merely
  for convenience. Use generics only when they materially simplify code.
- Prefer clear names and straightforward control flow. Keep comments about
  rationale, constraints and invariants, not line-by-line narration.
- Libraries must not exit the process, install signal handlers or silently
  mutate process-global settings.
- Treat observability as opt-in and follow ADR 0003 for structured logging.
  Use endpoint-local configuration and the internal logging facade. Keep Zap,
  Zerolog and OpenTelemetry out of the root module; only the explicitly
  imported nested adapter module owns its logger and trace dependencies.
  Do not use process-global loggers, emit unsolicited logs or leak credentials,
  message contents or sensitive identifiers.

## 7. SIP and network correctness

Follow the applicable approved RFCs and handoff requirements. Use the
standards as normative references, not as a reason to expand scope.

Where applicable:

- Keep message representation, parsing/serialization, transport,
  transaction and dialog responsibilities separate and explicit.
- Treat transport framing and SIP message semantics as distinct concerns.
  Handle fragmented/coalesced stream reads and message boundaries correctly.
- Define ownership of byte buffers, headers and bodies. Avoid aliasing
  mutable data across calls and goroutines unless explicitly documented.
- Handle valid header syntax, multi-value/repeated fields, case rules,
  optional elements and unknown extensions according to the relevant spec.
- Preserve required ordering, identifiers and wire semantics.
- Do not assume all requests have identical transaction behavior or that
  all transports use identical timers and retransmissions.
- State machines must have defined lifecycle, transitions, terminal states,
  timer ownership and cancellation. Avoid duplicate completion callbacks.
- Explicitly define behavior under duplicates, timeouts, retransmission,
  disconnects, shutdown and cancellation races where relevant.
- Separate network/storage errors from protocol-level outcomes.
- Account for address families, supported transports and interoperability
  profiles according to the agreed scope.
- Validate external inputs. Bound resource usage according to the approved
  policy, including message sizes, queue sizes, deadlines and concurrent
  work; avoid unbounded allocation and goroutine creation.
- Do not disable certificate validation or other safe defaults. Keep
  credentials and sensitive identifiers out of default logs and fixtures.

Do not assume that RTP/media, registrar, proxy, B2BUA, application-level
routing or a particular SIP extension belongs in the core library.
Implement these only when the approved architecture and scope require them.

## 8. Concurrency and resource ownership

- Every goroutine, timer, socket and background worker must have a clear
  owner and a defined termination path.
- Use context.Context for cancellable operations where appropriate.
  Propagate deadlines and cancellation through blocking work.
- Do not store contexts casually in long-lived objects or substitute
  context.Background for caller cancellation without a documented reason.
- Keep lock scope small. Avoid executing external callbacks, network I/O
  or potentially blocking operations under shared locks.
- Avoid data races, double-close, close/send races, deadlocks and goroutine
  leaks. Make repeated Close behavior explicit and test it.
- Document whether objects and callbacks may be used concurrently.
- Prefer deterministic clock and transport seams for testing behavior
  involving timers and network events. Do not over-engineer production
  abstractions solely to satisfy mocks.
- Avoid sleeps as synchronization in tests. Use explicit events,
  cancellation, bounded waits or controlled clocks.

## 9. Testing and verification

Every change needs tests proportionate to its behavior and risk.
Write tests from the approved specification rather than the original
library's test suite.

Use Go's testing package as the default. Prefer table-driven tests when
cases share a structure; use subtests for readable failure reports.
Cover positive, negative, boundary and regression cases.

As relevant, include:

- Unit tests for parsing, serialization, validation and state transitions.
- Protocol-level tests with independently authored messages and fixtures.
- Round-trip tests plus explicit known-good wire expectations.
- Local integration tests for supported transports and lifecycle behavior.
- Deterministic timer, ordering, duplicate, cancellation and shutdown tests.
- Race tests for concurrent use and resource cleanup.
- Bounded fuzz tests for input robustness and parsers, when appropriate.
- Benchmarks for performance-sensitive paths when making performance claims.
- Interoperability tests with independently available implementations,
  under an explicitly approved controlled test environment.

Do not interact with unapproved systems or external network services
during tests. Default CI must be reproducible without secrets or external
infrastructure except normal approved dependency retrieval.

Before requesting review, use project-defined equivalents of:

    gofmt -l <changed Go files>
    go test ./...
    go test -race ./...
    go vet ./...
    go build ./...

Run race tests where supported and use bounded timeouts for test suites.
Run existing linters, coverage checks and OpenSpec validation when available.
Do not add heavyweight tools or arbitrary coverage percentages without
agreement. Never silence assertions, skip flaky tests to obtain a pass,
or fabricate test output. Report failed, skipped and unrun checks with
the actual reason. No claim of passing unless the command completed.

## 10. Git and GitHub workflow

Work with GitHub as the authoritative remote repository.

- Respect existing branches, branch protection, CODEOWNERS, CONTRIBUTING,
  issue/PR templates, CI configuration and project conventions.
- Never commit secrets, credentials, personal traces, original GPL
  materials, temporary files, local analysis logs or generated binaries.
- Keep changes reviewable and limited to the active OpenSpec change.
- Inspect git diff and git status before reporting completion.
- Do not use destructive Git operations, rewrite shared history, force-push,
  merge PRs, publish releases or change repository settings without explicit
  authorization. Do not commit or push unless the maintainer requests it
  or has explicitly delegated that workflow.
- Where authorized to use issues and PRs, associate each with the active
  change and its acceptance criteria. Include scope, implementation
  approach, test evidence, public API impact and unresolved risks.
- Do not invent issue numbers, check statuses, approvals or remote results.
- Prefer GitHub Actions for project CI when CI is requested. Reuse existing
  workflows; propose Go versions and platform matrices based on support
  policy. Run build, tests, vet and race checks where appropriate.
- Use minimal workflow token permissions, avoid exposing secrets to
  untrusted code, and pin third-party actions according to repository policy.
- Maintain semantic versioning once the public API is released. Explicitly
  document breaking changes; never silently change stable API semantics.
- Keep README, package examples, GoDoc and changelog in sync with actual
  behavior. Examples must compile or be clearly marked illustrative.

## 11. Delegation and independent review

The primary agent owns architecture decisions, integration, coverage,
OpenSpec validation and communication with the maintainer.

Use registered custom agent roles when available. Choose subagents for
bounded independent work, not for duplicating the entire repository context.

Recommended roles:

- implementer: specific approved tasks and explicitly assigned files.
- test-engineer: independent tests derived from specs.
- code-reviewer: correctness, concurrency, API and maintainability.
- protocol-reviewer: consistency with normative protocol requirements.
- doc-reviewer: public API documentation and examples, if needed.

Do not assume these custom roles are configured. Use available roles or
perform the work directly if delegation is unavailable; report limitations.
Do not override configured role models/effort. Do not use nested delegation
unless the maintainer explicitly authorizes it.

Provide only relevant approved specs, tasks, file scope and acceptance
criteria. No original library materials. Coordinate file ownership so
parallel agents never edit the same file. Review and integrate each result.

Review findings must include severity, location, failure mode and proposed
correction. Address blocking correctness, race, leak, compatibility,
security and licensing issues. Do not treat reviewer approval as a
replacement for passing tests and maintainer approval.

## 12. Definition of Done

A change is review-ready only when:

- Its approved scope and handoff mapping are complete.
- Public API and protocol behavior match the accepted requirements.
- All implementation tasks are genuinely complete.
- Required tests exist and verification was run; limitations are explicit.
- No unresolved blocking reviewer findings remain.
- Relevant docs, examples and traceability records are updated.
- OpenSpec validation passes.
- The diff is coherent and contains no unrelated changes or prohibited
  materials.

A change is archived only after maintainer approval and successful
spec sync/archive. Do not conflate review-ready, merged and released.

## 13. Reporting and communication

Communicate with the maintainer in Russian unless requested otherwise.
Use English for code, identifiers, comments, GoDoc, specs, ADRs, README
and GitHub contributions, following established repository conventions.

At the end of each session report:

- Current OpenSpec change and status.
- Implemented requirements and relevant handoff references.
- Main files and public API changes.
- Tests and commands with actual results.
- Review findings and their resolution.
- Remaining risks or blockers.
- Next action and next recommended change.

Ask concise questions only when a missing decision affects correctness,
scope, architecture, public API or licensing. Make ordinary local coding
decisions independently and record significant tradeoffs.

## 14. Initial execution

If the repository contains only handoff specifications and no approved
architecture/roadmap, execute Section 4 only and stop for review.
Do not implement the library or create all detailed changes up front.

If architecture and roadmap are approved, resume the active change or
choose the next unblocked one and follow Section 5.

## 15. Release management

Follow [docs/releasing.md](docs/releasing.md) for all release candidates
and stable releases. Release publication, including commits, pushes, tags
and the GitHub Release, requires maintainer authorization for that release.
An explicit instruction to execute an agreed release plan authorizes those
publication steps within its scope.

- Use Go-compatible Semantic Versioning. Number release candidates as
  `vMAJOR.MINOR.PATCH-rc.N` and increment `N` for each replacement candidate.
  Obtain approval before selecting the first stable v1.0.0 public API.
- Release the root module and both optional logging modules at the same
  version from the same commit, using directory-prefixed adapter tags.
  Pin the adapters' root module requirements to that version and preserve
  the local development replacements.
- Update the English changelog, installation instructions and release notes.
  Verify scope, dependencies, licenses, accepted specifications and test
  evidence. Require successful CI for the exact release commit before tagging.
- Publish annotated tags together and verify each module from an independent
  Go project through the public module proxy with the workspace disabled.
  Publish one GitHub Release for the root tag after those checks, marking
  prereleases accordingly. Use GitHub's generated source archives.
- Treat published tags as immutable. Correct a faulty release with a new
  version and document the failure. Report the exact tags, CI results,
  external installation results and any outstanding documentation indexing.
