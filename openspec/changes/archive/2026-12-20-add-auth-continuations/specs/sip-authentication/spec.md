## ADDED Requirements

### Requirement: Optional Digest challenge notification

For a participating client and an applicable 401 or 407, an installed handler SHALL receive the authentication client, an opaque continuation, the challenged prepared request and the challenge response. A handler that declines SHALL leave normal synchronous preparation available.

#### Scenario: Decline a 401 with configured credentials

- **WHEN** an installed handler sees the original request and 401 response and declines the challenge
- **THEN** normal Digest processing SHALL return a prepared request with applicable Authorization

### Requirement: Single-use deferred Digest continuation

A handler that accepts SHALL defer preparation for later use through its original sending owner. The application SHALL retain the prepared request and copy any borrowed response data it uses after the callback. A submission attempt or abandonment SHALL consume the accepted token at most once even on failure. Abandonment SHALL send no request.

#### Scenario: Install credentials after the challenge callback

- **WHEN** an application accepts a 407, retains the request and copies the response, installs credentials after callback return and resumes through the original sending owner
- **THEN** the new transaction SHALL carry Proxy-Authorization, the original Call-ID, an incremented CSeq and a fresh Via branch

#### Scenario: Consume after rejection or abandonment

- **WHEN** the owner rejects the first submission or the application abandons the accepted challenge
- **THEN** later calls using that continuation SHALL fail without submitting a renewed request

#### Scenario: Reject changed identity on a retained request

- **WHEN** the caller changes Call-ID or CSeq on a retained alias and attempts to resume
- **THEN** the token SHALL be consumed without preparing or submitting the changed request
