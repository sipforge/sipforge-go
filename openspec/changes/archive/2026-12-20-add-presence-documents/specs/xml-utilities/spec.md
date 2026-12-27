## ADDED Requirements

### Requirement: Edit ordered XML attachments within the tree contract

The tree SHALL permit indexed insertion of detached children and detachment of direct children and attributes. An edit SHALL preserve unaffected order and SHALL reject incompatible attachment or cycles without modifying either tree.

#### Scenario: Insert and detach around an existing child

- **WHEN** a detached child is inserted before an existing child and then removed
- **THEN** the resulting children SHALL preserve their original order
- **AND** the removed element SHALL be reusable as a detached child

### Requirement: Size lexical XML and select exact end tag matching

The tree SHALL report the exact byte count for valid counted serialization with or without a declaration. Parsing SHALL offer case-sensitive end tag comparison under the same resource limits. Default lexical end tag comparison SHALL retain its ASCII folding behavior.

#### Scenario: Compare exact size and parser policy

- **WHEN** a caller sizes an XML tree and provides an exactly sized destination
- **THEN** the serializer SHALL write that byte count
- **AND** mixed-case closing tags SHALL fail with case-sensitive matching selected
