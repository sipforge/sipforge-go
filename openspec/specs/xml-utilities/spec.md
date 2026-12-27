# xml-utilities Specification

## Purpose
Preserve ordered lexical XML for signaling documents, with exact borrowed source ranges, independent tree copies and counted output.

## Requirements

### Requirement: Parse one exact-length XML element

The parser SHALL process exactly the supplied read-only byte slice and SHALL return one root on success. A root SHALL contain ordinary text or ordered elements, or be empty. Whitespace-only element parents SHALL have empty content. Empty input, nonmarkup, an incomplete element and a closing name that differs after ASCII folding SHALL fail. Limits SHALL bound input bytes, depth, elements and attributes.

#### Scenario: Parse a counted view of multiple buffers

- **WHEN** a caller supplies the first four bytes of bytes beginning with a complete R element
- **THEN** the parser SHALL accept R without reading or changing the suffix

### Requirement: Preserve borrowed lexical fields

The parsed tree SHALL preserve element and attribute names, prefixes and order, raw quoted attribute values and lexical entity and character references. A text leaf SHALL omit leading ASCII XML whitespace and preserve subsequent bytes. All nonempty parsed fields SHALL borrow their source ranges. A later successful or failed parse SHALL leave earlier parse results usable.

#### Scenario: Compare source spans and decoded text

- **WHEN** a caller parses a character reference followed by UTF-8 text and later edits a byte in the original range
- **THEN** the parsed field SHALL retain the lexical reference spelling and reflect the edit at its original length

### Requirement: Omit prolog and ordinary mixed markup around children

The lexical parser SHALL accept and omit an XML 1.0 declaration, leading comments and ordinary processing instructions before the root or between children. Node order SHALL remain unchanged.

#### Scenario: Parse through inter-child instructions

- **WHEN** a supported declaration and prolog precede a parent containing two children with a processing instruction between them
- **THEN** the result SHALL expose just those two children in order and the parent SHALL have empty content

### Requirement: Construct and clone independent XML storage

Constructors SHALL copy counted names and values. A constructed element SHALL start empty. A detached child or attribute SHALL append after existing entries. A duplicated subtree SHALL retain the structure, order and lexical bytes independently of the source tree and input.

#### Scenario: Duplicate a branch from borrowed input

- **WHEN** a caller clones a child subtree and then overwrites the original input
- **THEN** the duplicate SHALL remain usable and independent of later edits to its source

### Requirement: Find names using ordered ASCII comparisons

Direct child and next sibling lookup SHALL match ASCII names without regard to case while preserving stored spelling. Attribute lookup SHALL return the first match using the same name and optional value rule. A nil value SHALL allow all values and a supplied empty value SHALL match only empty. Direct child predicate lookup SHALL apply the name filter before calling the predicate in order and SHALL stop at the first acceptance.

#### Scenario: Find the first direct match by name and predicate

- **WHEN** two matching direct children and a nested match exist
- **THEN** the predicate SHALL see only eligible direct children in order and the lookup SHALL return its first accepted child

### Requirement: Serialize ordered lexical XML within the destination

The serializer SHALL emit stored valid UTF-8 names, ordinary text, attributes, children and reference spellings in tree order. Enabling the declaration SHALL add XML 1.0 UTF-8 before the root. Success SHALL return the complete byte count without a trailing zero. An undersized slice SHALL report failure without touching bytes outside its length.

#### Scenario: Count multibyte output and retain a guard byte

- **WHEN** a caller serializes lexical references and multibyte fields into a slice with a nonzero guard beyond its length
- **THEN** success SHALL count complete XML bytes and failure SHALL preserve the out-of-range guard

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
