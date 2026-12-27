# Design

Move branch usage activity, REFER sequence tracking, target refresh selection and local Contact versioning into `dialog`. Keep the endpoint's single admission point for dialog, transaction and usage attachment. Preserve generation checks, fork claims, BYE handling, SIPS Contact policy and wire behavior.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
