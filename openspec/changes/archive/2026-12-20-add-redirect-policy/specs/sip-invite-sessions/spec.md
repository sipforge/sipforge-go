## ADDED Requirements

### Requirement: Opt-in initial INVITE redirect policy

A 302 SHALL finish its INVITE transaction using the unsuccessful final ACK contract. When the application configured a policy, the session SHALL offer eligible Contact targets on the originating session. Without a policy or eligible target, the session SHALL disconnect with the received status.

#### Scenario: Ignore a redirect without policy

- **WHEN** an initial INVITE receives 302 and a caller has no redirect policy
- **THEN** the transaction SHALL acknowledge the failure and the session SHALL disconnect with 302 without a fresh attempt

### Requirement: Stable and unique redirect targets

The session SHALL consider redirect targets serially by preference, preserving response order among equal values. A later redirect MAY insert a higher preference ahead of an untried lower preference. Each URI, including the original Request-URI, SHALL enter the traversal at most once.

#### Scenario: Merge a second preference list

- **WHEN** the original response offers B and C and accepted B redirects to the prior A and B plus a preferred D
- **THEN** D SHALL precede C without offering A or B again

### Requirement: New INVITE for a followed redirect

An accepted target SHALL use a fresh INVITE transaction and Via branch, the next CSeq, and the original Call-ID and local identity and tag. Ordinary follow SHALL preserve To identity and explicit replacement SHALL use the chosen target as To. The redirecting response's To tag SHALL NOT carry over.

#### Scenario: Follow with identity selection

- **WHEN** an application follows a Contact distinct from the original called identity
- **THEN** the request SHALL target the Contact and its untagged To SHALL reflect the chosen follow action

### Requirement: Redirect skip, stop and defer

Policy SHALL support skip, stop and defer. Skip advances to the next eligible target or exhausts the search with the last result. Stop SHALL end locally without sending another request. Deferral SHALL hold the current candidate until a definitive decision resumes it.

#### Scenario: Resume after deferral

- **WHEN** the application resumes with skip after a deferred candidate
- **THEN** the next notification MAY occur synchronously and MAY omit a received message

#### Scenario: Stop or exhaust

- **WHEN** the application stops or skips the final candidate
- **THEN** the session SHALL disconnect and SHALL NOT start another attempt
- **AND** the stop case SHALL report a local cause and the exhaustion case SHALL retain the last final status

### Requirement: Finish or continue a redirect attempt

An ordinary unsuccessful followed attempt SHALL permit the next candidate. Exhaustion SHALL expose the final failure. Global failure SHALL end the search. Success SHALL use normal dialog acknowledgement and leave remaining candidates untried.

#### Scenario: Exhaust ordinary failures

- **WHEN** two accepted targets answer 500 and 486 respectively
- **THEN** each attempt SHALL handle its own failure ACK and the terminal session cause SHALL be 486

#### Scenario: Terminate traversal after success or global failure

- **WHEN** a followed candidate answers 200 or 603 while more candidates remain
- **THEN** normal ACK handling or global failure SHALL settle the session without trying another target
