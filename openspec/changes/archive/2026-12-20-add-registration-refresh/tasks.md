# Tasks

## 1. Confirm binding grants

- [x] 1.1 Match actual transmitted Contacts, retain separately owned response Contacts, and report per-binding and scalar intervals.
- [x] 1.2 Verify absent, zero and unrelated bindings, marker stability and supplied marker behavior across port changes.
- [x] 1.3 Verify grouped Service-Route exposure and no implicit Route installation.

## 2. Renew confirmed bindings

- [x] 2.1 Schedule the earliest effective grant using the endpoint timer and report bounded lead and due status.
- [x] 2.2 Verify renewed Contact and request Expires, stable Call-ID, new CSeq, and no send when disabled.
- [x] 2.3 Verify automatic cancellation, lane and reservation races, transport retention and successful explicit removal.

## 3. Report and select transport

- [x] 3.1 Verify live UDP binding, source socket changes and unchanged configured Contact.
- [x] 3.2 Verify owned Via override, transport-specific publication and replacement.
- [x] 3.3 Verify actual last transport value, explicit release, replacement and destruction.

## 4. Verify and archive

- [x] 4.1 Run format, test, race, vet, build, OpenSpec and local platform checks.
- [x] 4.2 Complete independent code and protocol reviews and resolve findings.
- [x] 4.3 Record evidence and verify readiness for synchronization and archive.
