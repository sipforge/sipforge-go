# secure-sockets Specification

## Purpose

Define TLS stream establishment, certificate policy and asynchronous application-data delivery for SIP over TLS. The behavioral requirements cover the macOS arm64 profile with OpenSSL and a select event queue polled by a single thread, subject to the options stated in each requirement. For TLS 1.3, the relevant protocol boundaries are defined in [RFC 9846 §§2, 4.4–4.5, 5.1 and 6.1–6.2](https://www.rfc-editor.org/rfc/rfc9846.html#section-2).

## Requirements

### Requirement: Secure stream configuration

An enabled TLS build SHALL allow creation of a secure stream socket with the caller's address family, event queue, callbacks and callback context. It SHALL accept a TLS version mask and cipher preferences supported by the backend.

#### Scenario: Configure an IPv4 secure stream

- **GIVEN** an initialized runtime and a live select queue
- **WHEN** a caller creates an IPv4 secure stream using the queue, a completion callback, its context, a TLS 1.2-only mask and a backend-supported cipher preference
- **THEN** creation SHALL succeed and the socket SHALL be usable to initiate negotiation with a compatible peer

### Requirement: Initialized secure stream defaults

The initialized secure stream configuration SHALL select IPv4 stream, backend-default versions and cipher preferences, an empty server name and no negotiation deadline. Peer enforcement, mandatory client certificates and server-name verification SHALL be disabled. It SHALL request whole-data sends, one receive or accept operation, and inheritance of the queue's callback concurrency setting.

#### Scenario: Inspect initialized settings

- **GIVEN** the verified OpenSSL/select build
- **WHEN** a caller initializes the default secure socket configuration without overrides and inspects it before creating a socket
- **THEN** it SHALL specify an IPv4 stream, backend-default protocol and cipher selectors, an empty server name and no negotiation deadline
- **AND** peer enforcement, mandatory client certificates and server-name verification SHALL be disabled
- **AND** whole-data send SHALL be enabled, the operation count SHALL be one and the callback concurrency setting SHALL request inheritance

### Requirement: TLS negotiation deadline resources

When configuring a negotiation deadline, the caller SHALL supply and service a timer scheduler alongside the event queue throughout the pending negotiation.

#### Scenario: Service both configured resources during a pending handshake

- **GIVEN** a live select queue, a live timer scheduler and an otherwise compatible loopback client and server configured with a negotiation deadline
- **WHEN** a connection goes pending and the caller services both resources through local negotiation completion
- **THEN** the client callback SHALL report the local negotiation result

### Requirement: Whole-data callback concurrency policy

Whole-data mode SHALL disable event queue callback concurrency for the secure socket, including when its callback concurrency setting requests inheritance from a queue that permits concurrency.

#### Scenario: Whole-data mode overrides inherited callback concurrency

- **GIVEN** a queue permitting callback concurrency and a secure socket configured for whole-data sends and queue concurrency inheritance
- **WHEN** the socket is registered with the queue for I/O
- **THEN** queue callback dispatch for that socket SHALL use the non-concurrent policy

### Requirement: Secure endpoint credentials

The caller SHALL be able to associate trust anchors with a secure endpoint before negotiation, and to configure a certificate and private key for its local identity. An outgoing client SHALL support a trust-only configuration for negotiation with a trusted server that does not require client authentication.

#### Scenario: Client supplies trust without an identity

- **GIVEN** a server with a certificate and matching private key and no client-certificate requirement
- **WHEN** a client configures the server's issuing authority as a trust anchor and negotiates with that server without loading its own certificate or key
- **THEN** the client SHALL establish the connection with strict peer verification enabled and otherwise compatible settings

### Requirement: Secure listener endpoint

A secure listener SHALL bind to the supplied local endpoint. When the supplied port is zero and listening starts successfully, its socket information SHALL report the selected nonzero port.

#### Scenario: Discover the loopback listening endpoint

- **WHEN** a secure listener with usable credentials starts on an IPv4 loopback endpoint with port zero
- **THEN** its socket information SHALL report the loopback address and a usable nonzero port

### Requirement: Immediate client negotiation result

The outgoing connection call SHALL distinguish immediate secure success, immediate error and a pending attempt. Immediate success SHALL mean local TLS establishment. An immediate error SHALL report failure directly.

#### Scenario: Interpret a synchronous result

- **WHEN** the outgoing secure connection call finishes synchronously with a success or error status
- **THEN** success SHALL mean that local TLS establishment has completed, and error SHALL report the failure directly
- **AND** the returned status SHALL distinguish either synchronous result from a pending attempt

### Requirement: Pending client negotiation result

An outgoing secure connection SHALL use the supplied local and remote endpoints. A pending attempt SHALL remain unestablished while negotiation is incomplete and SHALL report its local terminal status through the client connection callback.

#### Scenario: Pending negotiation completes successfully

- **GIVEN** a live client socket with a configured connection callback and context, targeting an available loopback TLS listener with compatible settings and a trusted server certificate
- **WHEN** the outgoing request returns pending and the caller polls through negotiation
- **THEN** socket information queried while negotiation is incomplete SHALL report an unestablished connection
- **AND** the completion callback SHALL identify the client socket and report success, and the socket information SHALL then report establishment

#### Scenario: Pending negotiation fails after transport connection

- **GIVEN** a TLS 1.2-only client and TLS 1.3-only loopback listener with usable credentials
- **WHEN** the outgoing request returns pending and the caller polls through negotiation
- **THEN** the client completion callback SHALL report failure on the client socket
- **AND** the client socket SHALL remain unestablished

### Requirement: Server negotiation result

The status-aware accept callback SHALL report the server's local negotiation outcome. A successful outcome SHALL provide an established accepted socket distinct from the listener and the client's endpoint. A failed outcome SHALL provide no usable established socket, even if a socket argument is present.

#### Scenario: Compatible client reaches a secure listener

- **GIVEN** a live listener with a status-aware accept callback and a compatible client
- **WHEN** the caller polls through successful server negotiation
- **THEN** the callback SHALL report success and supply an established accepted socket and the client's endpoint

#### Scenario: Client omits a required certificate

- **GIVEN** a TLS 1.2-only listener requiring a client certificate and a compatible client without identity credentials
- **WHEN** the caller polls through negotiation
- **THEN** the status-aware accept callback SHALL report a server-side failure and SHALL provide no usable established socket

### Requirement: Peer-local establishment outcome

Client connection completion and status-aware accept completion SHALL each report the local endpoint's negotiation result. A successful server accept SHALL be possible when the client ultimately rejects the server identity.

#### Scenario: Client identity rejection after local server success

- **GIVEN** a TLS listener presenting a trusted certificate for a different DNS name than the client expects, and strict peer and server-name verification enabled at the client
- **WHEN** the caller polls through an exchange in which the server completes negotiation locally before receiving the client's identity rejection
- **THEN** the server accept callback SHALL report success and the client connection callback SHALL report failure

### Requirement: Secure socket information

Socket information SHALL expose local and peer endpoints, local and remote certificate details, and a verification bitmask separate from operation status. An established connection SHALL expose the selected cipher. When socket information reports a protocol set in the verified default profile, it SHALL describe the configured version set. The actual negotiated version, where available separately, SHALL identify the selected version.

#### Scenario: Inspect a successful one-way authenticated connection

- **GIVEN** a client with no client credentials and a server with a trusted certificate, with client certificates optional and the profile's default configured protocol set inspected before negotiation
- **WHEN** both endpoints complete negotiation and inspect their live sockets
- **THEN** each SHALL expose its endpoints and negotiated cipher
- **AND** the client SHALL expose populated peer-certificate details for the presented server certificate
- **AND** an available server-side peer certificate record for the client SHALL have no presented certificate details
- **AND** the reported protocol set SHALL match the inspected configured version set, independently of the negotiated cipher
- **AND** if the selected version is separately available, it SHALL identify the single version used by that connection

### Requirement: Client trust enforcement

For otherwise compatible negotiation, strict client peer verification SHALL permit a valid server trust path and reject a server whose certificate is untrusted. With strict enforcement disabled, the same trust failure SHALL be reported on an otherwise established client connection.

#### Scenario: Trusted server with strict verification

- **GIVEN** a server presenting a valid certificate under the client's configured trust anchor, with strict peer verification enabled and name verification disabled
- **WHEN** the client completes TLS negotiation
- **THEN** the client completion SHALL report success and the verification mask SHALL be clear

#### Scenario: Untrusted server under strict and reporting-only policies

- **GIVEN** an otherwise identical server certificate and a client configured with an unrelated trust anchor and name verification disabled
- **WHEN** two connections are attempted, one with strict peer verification and one with strict peer verification disabled
- **THEN** the strict attempt SHALL report client-side failure
- **AND** the reporting-only attempt SHALL report client-side success with a trust failure in the client's verification mask

### Requirement: Verification status messages

The library SHALL provide a query that converts a verification mask into condition messages within the caller's supplied output capacity and reports the number returned.

#### Scenario: Explain a reported trust failure

- **GIVEN** a verification mask reporting a trust failure and space for its messages
- **WHEN** the caller requests status messages using that mask and capacity
- **THEN** the output SHALL describe the reported failure and the returned count SHALL equal the number of messages written

### Requirement: Server name indication

The client SHALL send a configured DNS server name as TLS server name indication independently of hostname verification. An empty name or a literal IP address SHALL omit server name indication. [RFC 6066 §3](https://www.rfc-editor.org/rfc/rfc6066.html#section-3) and [RFC 9846 §4.5.1.2](https://www.rfc-editor.org/rfc/rfc9846.html#section-4.5.1.2)

#### Scenario: Inspect the name offered to the server

- **GIVEN** a TLS peer able to observe server name indication and a client with server-name verification disabled
- **WHEN** the client negotiates separately with a DNS name, an empty name and a literal IP address configured
- **THEN** the peer SHALL observe the DNS name in the first exchange and no server name indication in either remaining exchange

### Requirement: Client service identity policy

When server-name verification is enabled, the client SHALL check the configured name against the presented certificate and flag a mismatching or absent reference name. Strict peer verification SHALL reject the mismatch. With enforcement disabled, an otherwise valid negotiation SHALL succeed with the mismatch flag. With server-name verification disabled, a mismatching DNS name alone SHALL not set that flag.

#### Scenario: Apply independent name checking to a trusted server

- **GIVEN** a server with an otherwise valid and trusted certificate and a client configured with a DNS name different from all its DNS subject alternative names, none of which contain wildcards
- **WHEN** the client negotiates with name checking and strict peer verification enabled, then with name checking enabled and strict verification disabled, and then with name checking disabled and strict verification enabled
- **THEN** the first connection SHALL fail at the client
- **AND** the second connection SHALL succeed with the identity mismatch flag set
- **AND** the third connection SHALL succeed without that flag

#### Scenario: Check an absent reference name

- **GIVEN** a trusted server, a client with server-name verification and strict peer verification enabled, and an empty reference name
- **WHEN** the client attempts TLS negotiation
- **THEN** it SHALL fail locally and report a service identity mismatch

#### Scenario: Check an IP reference against the certificate

- **GIVEN** a trusted server certificate containing the configured literal IP as an IP subject alternative name and a client with both checks enabled
- **WHEN** the client negotiates with that reference identity
- **THEN** the client SHALL establish the connection without an identity mismatch flag

### Requirement: Explicit certificate name matching

The certificate name matcher SHALL take certificate information, a DNS or IP reference and matching options. By default it SHALL use subject alternative names, compare DNS names case insensitively, match IP addresses exactly and exclude the subject common name. A supported wildcard SHALL occupy and match one entire leftmost DNS label, with at least two labels after it. The matcher SHALL report match or no match.

#### Scenario: Compare a DNS name and an IP reference

- **GIVEN** certificate information containing a DNS subject alternative name and an IP subject alternative name
- **WHEN** the caller uses default options for a case variant of the DNS name, the exact IP address and an unrelated reference
- **THEN** the matcher SHALL report success for the first two comparisons and no match for the third

#### Scenario: Match a single permitted wildcard label

- **GIVEN** certificate information whose only DNS subject alternative name is `*.example.test`
- **WHEN** the caller compares `one.example.test`, `one.two.example.test` and `example.test` with default options
- **THEN** only `one.example.test` SHALL match

#### Scenario: Reject a partially wildcarded label or a short suffix

- **GIVEN** separate certificates whose only DNS subject alternative names are `a*.example.test` and `*.test`
- **WHEN** the caller compares `abc.example.test` and `one.test` against their respective certificates with default options
- **THEN** both comparisons SHALL report no match

#### Scenario: Ignore a matching subject common name

- **GIVEN** a certificate with a matching common name and no matching subject alternative name
- **WHEN** the caller compares the reference name with default matching options
- **THEN** the matcher SHALL report no match. [RFC 9525 §§4, 6.1–6.4 and 7.4](https://www.rfc-editor.org/rfc/rfc9525.html#section-6)

### Requirement: Required client certificate

For a TLS 1.2-only listener configured to require client credentials, absence of a client certificate SHALL fail server-side negotiation even with strict server peer verification disabled. With strict server peer verification enabled, a valid certificate and matching key from a trusted issuer SHALL satisfy the requirement when the remaining settings are compatible.

#### Scenario: Absent client credentials with strict verification disabled

- **GIVEN** a TLS 1.2-only listener requiring a client certificate
- **WHEN** a client without credentials attempts negotiation while strict server peer verification is disabled
- **THEN** the server SHALL report a failed negotiation

#### Scenario: Trusted client credentials with strict verification enabled

- **GIVEN** a TLS 1.2-only listener requiring a client certificate and enforcing peer verification
- **WHEN** a client with a suitable certificate and matching private key from an issuer trusted by that listener attempts otherwise compatible negotiation
- **THEN** the server SHALL report successful negotiation and expose the presented client certificate on the accepted socket

### Requirement: Application verification callback

During certificate verification the configured callback SHALL receive the socket and the local role and SHALL be able to query verification information before establishment. A false return SHALL abort negotiation even for a trusted certificate with clear verification flags. A true return SHALL allow verification to continue. The callback MAY run multiple times during one handshake.

#### Scenario: Reject an otherwise trusted certificate

- **GIVEN** otherwise compatible credentials with a trusted peer certificate and a configured application verification callback
- **WHEN** the callback inspects the not-yet-established socket and rejects the certificate on separate attempts with strict and reporting-only peer verification
- **THEN** each attempt SHALL fail locally even when the built-in verification flags remain clear

#### Scenario: Continue verifying a trusted certificate

- **GIVEN** an otherwise successful trusted connection with an outgoing client that configures an application verification callback returning true
- **WHEN** the client starts negotiation and the caller polls through completion
- **THEN** the verification callback SHALL be invoked with the outgoing socket and the client role and SHALL be able to query verification information while that socket is unestablished
- **AND** the client connection completion callback SHALL report success

### Requirement: Accepted secure socket lifetime

A successfully accepted secure socket SHALL remain established and usable for bounded application-data transfers after its listener closes, while both endpoints and their supporting resources remain live.

#### Scenario: Exchange bytes after closing the listener

- **GIVEN** a secure loopback connection established at both endpoints and a successful accept reporting the client's endpoint
- **WHEN** the caller closes the listener alone, starts reads on both connected sockets and sends a distinct short payload in each direction while polling the queue
- **THEN** each endpoint SHALL receive its peer's plaintext in stream order
- **AND** the accepted socket SHALL remain available for independent close

### Requirement: Secure stream read start

On an established secure socket, a single read start with positive buffer capacity SHALL enable plaintext callbacks. The caller SHALL be able to request allocated storage or provide one writable buffer per configured receive operation and SHALL keep the backing storage available while reading. The callback SHALL expose the socket, buffer, length and read status. A true return SHALL allow automatic continuation.

#### Scenario: Start one read with caller-supplied storage

- **GIVEN** an established secure socket configured for one receive operation and a live writable buffer of positive capacity
- **WHEN** a caller starts reading once, the peer sends a short plaintext payload and waits for its delivery before sending another, and the caller polls and returns true from each successful callback
- **THEN** successive successful callbacks SHALL identify the socket and deliver the payloads in order through byte counts within the configured capacity
- **AND** delivery SHALL be interpretable without relying on corresponding send or TLS record boundaries

### Requirement: Immediate secure send

A bounded secure send SHALL take an established socket, an operation identity, a readable plaintext buffer and a requested count. Immediate success SHALL report the plaintext byte count and SHALL produce no send completion callback for that operation. Immediate failure SHALL return an error status instead of pending acceptance. Local success SHALL describe the submission result, independently of peer reception.

#### Scenario: Submit one byte on an idle secure connection

- **GIVEN** an established loopback secure connection with a send completion callback configured and no other sends outstanding
- **WHEN** a one-byte send returns immediate success and the caller polls
- **THEN** the call SHALL report one byte
- **AND** polling SHALL produce no send completion callback for that operation

#### Scenario: Reject a send at submission

- **WHEN** a secure send fails during submission
- **THEN** the call SHALL return an immediate error rather than accepting the operation as pending

### Requirement: Pending secure send lifetime

The caller SHALL retain the plaintext buffer and original operation identity of a pending secure send until its terminal completion, including through close when close ends the operation.

#### Scenario: Retain the operation when sending becomes pending

- **GIVEN** one pending secure send, its buffer and operation identity retained, and a live sending socket with a configured completion callback
- **WHEN** terminal completion is dispatched while those inputs remain live
- **THEN** the callback SHALL correlate to the same operation identity

### Requirement: Pending secure send result

A pending nonempty secure send SHALL report its local terminal result through the configured completion callback with the original operation identity. A positive result SHALL be the plaintext byte count and a negative result SHALL encode the error status as its magnitude. With whole-data mode, successful completion SHALL report the full requested count. Failure MAY follow local transmission of a prefix.

#### Scenario: Observe the result of a pending whole-data send

- **GIVEN** a pending nonempty secure send with whole-data mode enabled, a configured completion callback and retained buffer and operation identity
- **WHEN** the operation reaches a terminal result
- **THEN** the callback SHALL identify the original operation
- **AND** success SHALL report a positive result equal to the full requested plaintext count
- **AND** failure SHALL report a negative result encoding the error status as its magnitude, including when a prefix was already transmitted

### Requirement: Pending secure send cancellation

In the verified non-racing close case with one pending secure send, closing the sending socket SHALL dispatch one send callback with the original operation identity and a cancellation result before close returns.

#### Scenario: Close with a pending secure send

- **GIVEN** one pending secure send with its original buffer and operation identity retained, a configured send completion callback and a peer that is not draining the connection
- **WHEN** the sole polling thread closes the sending socket and later polls again
- **THEN** the callback SHALL run before close returns with the original operation identity and a negative result representing cancellation
- **AND** later polling SHALL produce no second completion for that send

### Requirement: Secure stream receive remainder

A continuing secure stream read SHALL allow the callback to retain a suffix by moving it to the beginning of the supplied buffer and returning its length. With sufficient space, the next data callback for that buffer SHALL present the saved suffix followed by newly read bytes.

#### Scenario: Retain and extend a plaintext suffix

- **GIVEN** a started secure stream read configured for one receive operation with an application-supplied buffer large enough to hold a retained byte plus new data
- **WHEN** the read callback receives `xa`, moves `a` to the buffer start, reports one retained byte and returns true, and the peer then sends `b`
- **THEN** polling SHALL deliver `ab` and byte count two in the same buffer through the read callback

### Requirement: Secure read continuation stop

Returning false from a secure stream read callback SHALL stop that receive chain.

#### Scenario: Stop the only started read chain

- **GIVEN** one started secure read chain on a live established connection
- **WHEN** the read callback returns false and the caller polls after the peer sends additional plaintext, without starting another read
- **THEN** no further read callback SHALL be delivered for that read chain

### Requirement: Secure peer close observation

A continuing read observing peer termination or failure SHALL report a non-success status. It MAY supply retained bytes or an absent buffer with zero bytes. In the verified peer-close case, the callback SHALL report EOF with an absent buffer and zero bytes even after the caller retained a byte. API-level EOF alone SHALL NOT establish receipt of a TLS close_notify alert. [RFC 9846 §6.1](https://www.rfc-editor.org/rfc/rfc9846.html#section-6.1)

#### Scenario: Peer close with a retained byte

- **GIVEN** one started secure read chain and a prior data callback that saved one byte at the beginning of the receive buffer, reported length one and returned true
- **WHEN** the peer closes its secure socket without sending more data and the caller polls
- **THEN** the read callback SHALL report EOF with an absent buffer and a byte count of zero.

#### Scenario: Close the receiver from its terminal callback

- **GIVEN** the peer-close case with one started read and one retained byte
- **WHEN** the caller closes the receiving secure socket from its EOF callback, returns false and continues polling on the same thread
- **THEN** that close SHALL succeed and no further terminal callback SHALL occur for that read chain

### Requirement: Secure close with an undispatched read

When close and polling do not race, closing a secure socket with one armed read before its first dispatch SHALL end the socket's lifetime and suppress that read callback. The caller SHALL keep its callback context and read storage live through close.

#### Scenario: Close before polling an armed read

- **GIVEN** a live established secure socket with one read armed, its callback context and read storage retained, and no read callback yet dispatched
- **WHEN** the sole polling thread closes that socket and polls its queue again
- **THEN** the read callback SHALL occur neither during close nor during the later poll
