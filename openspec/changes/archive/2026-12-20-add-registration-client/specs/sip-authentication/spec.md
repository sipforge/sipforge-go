## ADDED Requirements

### Requirement: REGISTER Digest continuation outcome

A deferred REGISTER challenge SHALL keep its admitted operation busy until the application resolves or abandons the continuation. A renewed REGISTER SHALL use the preserved Call-ID, successive CSeq and a fresh Via branch. Abandonment SHALL complete once with cancellation and the original challenge status and SHALL emit no renewed request.

#### Scenario: Resume or abandon the received registration challenge

- **WHEN** an application accepts a challenge then submits a valid renewal
- **THEN** its Authorization or Proxy-Authorization and successive wire identity SHALL be visible to the registrar

#### Scenario: Abandon a deferred origin challenge

- **WHEN** an application abandons an accepted 401 continuation
- **THEN** the terminal result SHALL carry cancellation and 401, and no retry SHALL be sent

### Requirement: REGISTER challenge decision readiness

The application SHALL be able to await processing of its handler decision. Copied continuation values SHALL share readiness and one claim. The readiness signal SHALL close after either acceptance or refusal and an accepted continuation SHALL be usable once readiness is signaled, subject to normal cancellation.

#### Scenario: Schedule an asynchronous challenge decision

- **WHEN** a handler publishes a copy of the offered continuation and returns acceptance
- **THEN** the application SHALL be able to wait for readiness and claim that copy without an endpoint ingress barrier
