## Context

Roadmap 05 covers `handoff/openspec/specs/integrity-utilities/spec.md` requirements 1–10. Verify the standard-library operations directly. The specified MD5 and SHA-1 vectors are legacy interoperability fixtures. This change enables no authentication policy.

## Goals / Non-Goals

- Establish the input counts, output lengths and storage preservation through standard-library APIs.
- Keep this change focused on interoperability fixtures and counted results. Future protocol consumers own their algorithm selection and input validation.

## Decisions

- Use `crypto/md5` and `crypto/sha1` through `hash.Hash.Write`, `Sum` and `Reset`. Pass a zero-length destination view with sufficient capacity to append the full digest into caller storage. Verify empty, incremental and binary cases with literal expected results. See [RFC 1321](https://www.rfc-editor.org/rfc/rfc1321.html) and [RFC 3174](https://www.rfc-editor.org/rfc/rfc3174.html).
- Use `crypto/hmac.New` for the supplied MD5 and SHA-1 compatibility vectors. Compare independent single-write and incremental operations. Create a fresh MAC when the key changes. Use [RFC 2104](https://www.rfc-editor.org/rfc/rfc2104.html) and [RFC 2202](https://www.rfc-editor.org/rfc/rfc2202.html) vectors and verify 64- and 65-byte keys and the known 80-byte vector.
- Use `base64.StdEncoding.AppendEncode` and `AppendDecode` on a destination view whose length is zero and capacity is the supplied writable extent. `EncodedLen` and `DecodedLen` give sufficient capacity for canonical input. On the verified Go versions, `AppendDecode` calculates the output extent excluding padding and passes a bounded slice to `Decode`. Use the returned slice length to report the actual count. Verify both guard regions and the unused writable suffix on incomplete groups, complete groups, larger inputs and empty input. [Go base64 documentation](https://pkg.go.dev/encoding/base64), [RFC 4648 §4](https://www.rfc-editor.org/rfc/rfc4648.html#section-4).
- The standard APIs are sufficient for the accepted slice, including preservation of decoded suffixes for valid input. Keep the tests in the existing root package. No production wrapper or dependency is needed.

## Risks / Trade-offs

- Append APIs may allocate when given insufficient capacity. The contract and fixtures assume the documented sufficient capacity and verify that output stays in caller storage when nonempty.
- This change verifies valid standard Base64. Consumer changes own malformed input and acceptance policy.
