# Design

Point compatibility aliases directly to the applicable domain types, constants and error values. Retain the root endpoint constructor, configured root logging SPI and existing names. Document canonical import paths and demonstrate that mixed root, endpoint and domain use compiles.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
