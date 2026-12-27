## Context

Roadmap 01 maps to handoff `text-utilities` requirements 1–14. The approved Go adaptations and ADR 0001 give precedence to exact slices and counted output. RFC 3986 §2.1 defines the percent-encoded octet spelling. URI-level validation belongs to the URI change.

## Goals / Non-Goals

- Provide byte operations that cannot access bytes beyond a supplied slice.
- Preserve the differences between borrowed, copied and caller-provided storage.
- Leave scanner cursor behavior to roadmap 02.

## Decisions

- Use module `github.com/sipforge/sipforge` from the configured origin. Use `go 1.25.0` with no toolchain directive.
- Use slice assignment and full slice bounds for borrowing, `bytes.Clone` for ownership, `copy` for bounded copies, `bytes.Compare` on clamped prefixes for byte ordering, `bytes.Trim`, `TrimLeft` and `TrimRight` with the six-byte ASCII cutset for trimming, and `strconv.AppendUint` for decimal formatting with caller storage. Verify these operations directly in tests.
- Use `ByteSet` as a zero-value empty set over 256 possible bytes. Provide `(*ByteSet).Add(b byte)` and `(ByteSet).Has(b byte) bool`.
- Use `EncodePercent(dst, src []byte, allowed ByteSet) (int, error)`, `DecodePercent(dst, src []byte) (int, error)` and `UnescapePercent(src []byte) []byte`. The two destination forms take separate input and output storage. They return `io.ErrShortBuffer` and zero bytes written when the output would exceed the destination length. Encode with uppercase hex. Decode each valid triplet once and preserve other bytes verbatim. The convenience decoder returns a length-capped borrow if no valid escape is present and independent storage otherwise.
- Use `CompareFold(a, b []byte) int` for ASCII-only case folding, with bounded comparisons obtained by passing clamped prefixes. General Unicode case folding would change the ordering contract.
- Use `ParseIntPrefix(src []byte) (int64, int, error)` and `ParseUintPrefix(src []byte) (uint64, int, error)`. Locate the prefix on bytes and delegate conversion and clamping to `strconv`. Consumed length includes skipped spaces or tabs, a valid sign and all prefix digits, including on overflow. A syntax failure consumes zero bytes. Use `errors.Is` with `strconv.ErrSyntax` and `strconv.ErrRange`. A clamped signed value distinguishes upper from lower overflow. Omit the unchecked conversion.
- Benchmark on an exact-capacity, caller-owned text span with preserved interior and final NULs, using a nonzero guard and an adjacent span in separate correctness fixtures. Measure borrowed operations separately from copies and decoded allocations.

## Handoff dispositions

| Source requirements | Go acceptance |
| --- | --- |
| 1–2 | Preserve the allowed-set transformation and output limits using destination length. |
| 3–4 | Preserve the single pass and literal malformed spelling. Caller slices and ordinary Go ownership replace the allocation provider. |
| 5 | Verify the built-in slice view directly. |
| 6–7 | Preserve independent duplication and longest-prefix copying. Omit the terminated forms and their reserved byte, and verify exact counts and unchanged guards. |
| 8 | Preserve signed ordering and ASCII folding for counted prefixes. Omit the terminated operand and compare through interior zeros. |
| 9 | Verify direct trimming with a six-byte ASCII cutset. |
| 10–12 | Preserve checked prefix syntax, value, range direction and saturation. Return results and errors in place of output arguments. |
| 13 | Replace the unchecked zero result with a test distinguishing numeric zero from syntax failure. |
| 14 | Preserve unpadded digits and the count. Omit the final sentinel and check exact one-byte output for zero. |

## Risks / Trade-offs

- A short destination can require a sizing pass before output. This keeps the destination intact on failure and avoids allocating a temporary result.
- An unescaped borrow depends on stable input. Callers that need an independent copy can use `bytes.Clone`.
