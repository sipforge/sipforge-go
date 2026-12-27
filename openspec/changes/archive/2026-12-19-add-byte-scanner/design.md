## Context

Roadmap 02 covers `handoff/openspec/specs/text-utilities/spec.md` requirements 15–24. The exact-slice and error-return adaptations in `docs/go-requirements.md` supersede the source's terminated input and syntax callbacks. SIP continuation recognizes indentation after CRLF, consistent with RFC 3261 §25.1 and verified erratum 7529. Header parsing and normalization have their own changes.

## Goals / Non-Goals

- Scan immutable counted text with borrowed, length-capped results and no allocation on ordinary reads.
- Keep byte, line and column coordinates across all cursor movement.
- Leave escape-aware URI and SIP grammar to the owning changes.

## Decisions

- Retain the existing value type `ByteSet`. Add `NewByteSet(literals string) ByteSet`, `ASCIILetters() ByteSet`, `ASCIIDigits() ByteSet`, `(*ByteSet).AddRange(first, end int)`, `(*ByteSet).Remove(b byte)`, `(*ByteSet).RemoveRange(first, end int)`, `(ByteSet).Union(other ByteSet) ByteSet` and `(ByteSet).Invert() ByteSet`. Range endpoints clamp to 0–256, with empty or reversed ranges doing nothing. Value assignment duplicates membership.
- Use `NewScanner(src []byte, mode SkipMode) Scanner`. Configuration modes are `SkipNone`, `SkipHorizontal`, `SkipContinuation` and `SkipNewline`. Apply the mode at initialization and after ordinary reads. Explicit line movement stops immediately after the consumed line break. `SkipHorizontalSpace()` skips space and tab at the current cursor regardless of mode.
- `EOF() bool` reports exhaustion. `Position() Position` returns `Position{Offset, Line, Column int}`, using a byte offset and column from zero, and a line from one. CRLF counts as one break, including when fixed reads split the pair. Standalone CR and LF affect coordinates when consumed but auto-skipping recognizes CRLF only.
- Cursor methods:
  - `PeekMembers(set ByteSet) ([]byte, byte, error)` and `PeekUntil(set ByteSet) ([]byte, byte, error)` give a borrowed prefix and the following byte without advancing. Following byte is zero at the end, and prefix length relative to the remaining extent distinguishes a real zero byte.
  - `ReadMembers(set ByteSet) ([]byte, error)` requires at least one member. `ReadByte() (byte, error)`, `Read(n int) ([]byte, error)` and `Advance(n int, skip bool) error` consume fixed lengths, rejecting a negative count or a count beyond the range. A zero-length operation is a no-op.
  - `ReadUntil(set ByteSet) []byte`, `ReadUntilByte(delimiter byte) []byte` and `ReadUntilAny(delimiters string) []byte` consume the preceding range, which may be empty. With auto-skip disabled the delimiter remains unconsumed. Use `bytes.IndexByte` for one delimiter and byte membership for literal sets to preserve non-ASCII bytes.
  - `ReadQuoted(pairs ...QuotePair) ([]byte, error)` uses `QuotePair{Open, Close byte}` to read a complete ordinary quoted span. Quote pairs supply literal delimiters. Escape-aware quoted strings belong to their consuming grammar.
  - `ReadNewline() error` accepts CRLF, CR and LF. `SkipLine()` skips through the first line break or to the end of an unterminated line.
- Methods return a `*ScanError` on syntax or bounds failures with an exported `Position` field. Required failure cases preserve the cursor and capture its position. An unterminated quote leaves the cursor at the opening byte and reports the end-of-input position. Any error text identifies the operation and location without echoing input. Byte and span reads respect the source length and keep it immutable.

## Handoff dispositions

| Source | Accepted Go behavior |
| --- | --- |
| 15 | Exact-length slices and borrow checks replace input termination. |
| 16–23 | Preserve set operations, lookahead and scanning semantics, with counted output. |
| 24 | Return positioned errors instead of invoking a callback. |

## Risks / Trade-offs

- Borrowed spans keep their backing bytes live. Callers need an independent copy to retain selected data after storage reuse.
- Automatic whitespace handling is opt-in. Header-continuation mode stops at an unindented line and never interprets unrelated bytes as a SIP header.
