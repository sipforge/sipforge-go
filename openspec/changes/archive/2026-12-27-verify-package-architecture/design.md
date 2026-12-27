## Context

Roadmap change 87 verifies the completed refactor. The architecture and
ownership boundaries are specified by ADR 0004. ADR 0003 governs the logging
modules. The source requirements remain in the read-only handoff.

## Decisions

1. Inspect transitive production imports with Go 1.25.0 and workspace mode off.
   Standalone packages must remain usable without importing the endpoint.
   Endpoint composition must remain independent of higher-level clients
   and usages.
2. Build an external default endpoint client and inspect package and module
   dependencies and its binary metadata. Exercise each optional adapter
   in its own module.
3. Match coverage entries to the source capability, requirement title,
   line and scenario count. Verify referenced evidence and archive paths.
4. Record full ordinary and race results, focused profiles, formatting,
   vet, build and strict OpenSpec validation.

## Verification

Run the repository with normal dependency retrieval disabled and use
existing local fixtures. The maintainer waived separate code review for
this behavior-preserving refactor.
