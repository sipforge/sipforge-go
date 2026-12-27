# Spec Delta

## Purpose

Define the values, ownership and wire behavior of SIP header fields, beginning with generic rows.

## ADDED Requirements

### Requirement: Generic fallback and value construction

An ordinary unregistered header SHALL retain its supplied name and unsplit text value as a generic field. The caller SHALL be able to construct generic string, unsigned decimal and ordered comma-and-space list values.

#### Scenario: Preserve an unknown row and construct a numeric row (handoff sip-header-fields 39–40)

- **WHEN** a caller parses an ordinary unregistered field containing commas or writes a constructed unsigned generic field
- **THEN** the parsed field SHALL retain its spelling and unsplit value
- **AND** the written number SHALL be represented by its decimal digits and parse back as a generic value

### Requirement: Generic field ownership and copies

An owning generic field SHALL capture independent name and value bytes. A borrowed field SHALL depend on stable input. A deep copy SHALL keep independent name and value bytes and a shallow copy SHALL preserve the dependency on the original bytes.

#### Scenario: Read a copied value after source reuse (handoff sip-header-fields 41–42)

- **WHEN** a caller constructs an owning field or deeply copies a borrowed field, then overwrites the original source
- **THEN** the independent value SHALL still encode its original name and value
- **AND** a shallow copy SHALL remain usable while its shared bytes remain stable
