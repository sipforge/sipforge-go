# Design

## Context

The approved Go adaptation parses a counted slice exactly as supplied and leaves input unchanged. The lexical XML tier retains prefix spellings, quoted bytes, reference text and the ordinary leaf text spans. Later typed packages interpret the corresponding meanings and use their own semantic validation.

## Decisions

### Parsing and ownership

Parse a single UTF-8 element from a bounded slice. The returned element and attribute records belong to Go. The parsed byte fields borrow exact ranges with capacity clipped to each range. Keep input alive and stable while using the result. A new parse owns its structure and preserves previous results. Adopt limits of 1 MiB input, 128 nested elements, 16,384 elements and 32,768 attributes.

The Go 1.25.0 decoder probe rejected valid Fifth Edition names beginning outside the Basic Multilingual Plane and multi-colon XML Names, accepted attributes without intervening whitespace and decoded content references. Scan bounded source ranges directly and share the lexical XML name, character and reference checks with the writer. Accept one root, empty elements, ordinary leaf text and element-only parents. Omit XML 1.0 declaration, ordinary comments and processing instructions from the model. Inline XML declarations outside the prolog, DTD, CDATA and non-whitespace mixed tree content fall outside this lexical profile. Match closing lexical names using the handoff's ASCII folding rule and preserve the original opening name. [W3C XML 1.0 §§2–4](https://www.w3.org/TR/REC-xml/) · [Go encoding/xml](https://pkg.go.dev/encoding/xml)

### Tree operations

Element names and leaf content and attribute names and values are counted byte slices. Constructors copy fields. Keep ordered element and attribute lists private, return independent list snapshots and reject attaching an already attached object or cycle. Clone copies all counted fields and structure into a detached subtree. ASCII case-fold comparisons preserve non-ASCII bytes exactly. An omitted attribute value permits all values and an explicit empty slice matches only empty values. FindChild optionally runs a synchronous Go predicate so the caller can capture typed context. NextSibling never wraps or descends.

### Output

MarshalTo serializes to the length of the caller's writable slice and bounds output nesting to 128 elements. It validates lexical names and ordinary content, writes attributes and children in stored order, uses a safe quote delimiter and preserves supplied valid references. It returns the exact written byte count on success, optionally writes the standard XML 1.0 UTF-8 declaration, and emits no terminator. An insufficient destination returns io.ErrShortBuffer and can retain a partial document inside the supplied slice. Use a destination disjoint from borrowed tree storage.

## Risks / Trade-offs

- Borrowed spans keep their source storage alive as long as those fields are referenced.
- The lexical tier leaves XML namespace binding and schema validation to the typed consumer.
- Serializer validation protects constructed and edited fields, which are mutable even when the tree structure is private.
