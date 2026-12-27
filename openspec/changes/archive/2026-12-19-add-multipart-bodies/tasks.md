## 1. Multipart operations

- [x] 1.1 Parse MIME framing with counted payload and header borrows, receiver padding, closing boundary validation and raw span integrity.
- [x] 1.2 Implement construction, prepared parts, lookup, media defaults, deep copying and SIP body access.
- [x] 1.3 Implement bounded standalone and SIP serialization, metadata generation, nested parts and collision checks.

## 2. Verification

- [x] 2.1 Verify the public behavior against handoff scenarios and compare representative data with Go NextRawPart.
- [x] 2.2 Pass the compatibility matrix, focused fuzz and performance validation, independent reviews and strict OpenSpec checks.
