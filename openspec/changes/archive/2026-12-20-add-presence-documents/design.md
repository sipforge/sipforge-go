## Context

Handoff presence requirements 23–33 and 49–51 define PIDF documents and publication content. This change uses the accepted lexical XML tree and publication client. The Go exact-length and copying adaptations apply.

## Decisions

- Place the public PIDF types in the approved `presence` package. `NewPIDF(entity string)` constructs an independent zero-tuple document. `ParsePIDF(input []byte)` borrows its lexical XML. `DecodePIDF(input []byte)` returns an owned document and the first eight typed tuple entries. Check the XML namespace URI and case-sensitive local names. Preserve foreign nodes in the raw tree. Return ErrInvalidPIDF, an absent document and an absent projection on parse failure.
- Keep lexical access to tuple ID, contact, priority and timestamp as counted bytes. A raw note has separate root and tuple locations and can carry xml:lang. Copied field operations own their bytes. The separately named borrowed timestamp replacement requires an existing timestamp and retains exactly the supplied span.
- Expose ordered XML insertion, detachment and exact checked output sizing in xmltree. Raw PIDF writers include the UTF-8 declaration and keep counted output. Mutators place status, foreign tuple extensions, contact, notes and timestamp in their wire order. Allow a valid foreign-only status. Keep root extensions after tuples and notes. Applications can inspect extensions through the lexical tree.
- Use `TupleStatus` for typed ID, basic availability, contact and the corresponding decoded tuple view. `BuildPIDF(entity string, entries []TupleStatus, options PIDFBodyOptions)` returns an independently owned application/pidf+xml SIP body. It emits all entries in order, preserves supplied XML IDs and allocates fresh IDs for missing values. Use UTC RFC 3339 timestamps sampled once per body by default. Allow an injected clock and explicit timestamp omission. Typed decoding owns the projected values and raw subtree.
- Attach the body to ordinary initial or modifying presence PUBLISH drafts. Retain the application's selected IDs in replacement bodies. Keep the existing bodyless refresh and removal rules.

## Verification

Use independent XML documents and local SIP peers to verify namespace scoping, PIDF order, optional and borrowed values, first-eight projection, bounds, timestamps and tuple identity across PUBLISH. Compare emitted XML with the standard library decoder and the lexical exact-length writer.
