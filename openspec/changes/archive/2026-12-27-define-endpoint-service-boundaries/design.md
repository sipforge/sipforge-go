# Design

The accepted architecture is recorded in [ADR 0005](../../../docs/adr/0005-endpoint-services.md). Start with independent runtime services. Preserve the journaled lifetime and scheduler contracts, and keep a single commit point for joint admission of transactions and dialogs. Follow the dependency order in the roadmap. Verify imports, public examples, acceptance coverage, and ordinary and race suites.
