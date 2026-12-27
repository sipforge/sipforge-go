## ADDED Requirements

### Requirement: Frozen custom header parser registration

A configured parser SHALL freeze registrations for unique SIP header names and optional aliases. Registered names SHALL match under ASCII folding in standalone value, header list and full message parsing. The callback SHALL receive a borrowed counted field value and report a complete consumed extent and its resulting header. Parser-local registrations SHALL retain the encountered wire spelling and remain isolated between endpoints.

#### Scenario: Resolve a custom field and alias (handoff sip-header-fields 35–36, 38)

- **WHEN** a configured endpoint parser receives a registered full name or alias using any supported entry point
- **THEN** it SHALL invoke that registration and expose the returned header value
- **AND** a separate endpoint without that registration SHALL retain ordinary generic behavior

### Requirement: Recover from custom field syntax errors

A custom parser failure or incomplete consumption SHALL reject the field without generic fallback. Standalone value parsing SHALL report the failure directly. Default header list and whole-message parsing SHALL retain valid surrounding rows and report encountered names in enabled diagnostics. Header list stop-on-error SHALL return the valid prefix.

#### Scenario: Reject one registered field (handoff sip-header-fields 37)

- **WHEN** a custom parser rejects a field between two valid rows
- **THEN** default recovery SHALL preserve those valid rows in order and expose the rejected field's diagnostic
- **AND** stop-on-error list parsing SHALL return only the previous valid rows
