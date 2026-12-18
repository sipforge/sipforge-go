# dns-resolution Specification

## Purpose

Defines how applications submit and complete DNS queries, reuse cached results, and resolve service endpoints through SRV records. The verified network profile uses loopback UDP peers, system fallback disabled, and one thread for submission and event processing. A cold request has no reusable cached result for any DNS key needed by the request.

RFC 2782 treats a sole root SRV target as an explicit service-unavailability marker. [RFC 2782, Usage rules](https://www.rfc-editor.org/rfc/rfc2782.html#page-5)

## Requirements

### Requirement: Resolver settings

The resolver SHALL provide default settings and allow the caller to read and update them. The caller SHALL be able to configure a retransmission delay in milliseconds, a transmission budget, and DNS server endpoints.

#### Scenario: Read back updated retry settings

- **GIVEN** a newly initialized resolver
- **WHEN** the caller reads the default settings, changes the delay and budget to supported values and reads them again
- **THEN** the resolver SHALL report the updated millisecond delay and transmission budget

#### Scenario: Explicit server endpoint

- **GIVEN** a resolver with system fallback disabled
- **WHEN** the caller configures a numeric server address and an explicit UDP port and submits a valid uncached query
- **THEN** the resolver SHALL direct the query to that address and port

### Requirement: Query submission

The resolver SHALL accept a query with a valid name, record type, reserved options set to zero, completion callback and caller data when a resolution path is configured or a usable cache entry exists. An accepted query that remains pending SHALL expose a query handle when requested.

#### Scenario: Cold submission

- **GIVEN** a resolver with a configured server and no cached or pending query for the requested name and type
- **WHEN** the caller submits a valid query, requests a handle and has yet to process the reply
- **THEN** submission SHALL report success and return a non-null pending handle
- **AND** the resolver SHALL defer the completion callback until event processing

#### Scenario: No configured server

- **GIVEN** a fresh resolver with no configured server and system fallback disabled
- **WHEN** the caller submits a valid uncached query
- **THEN** submission SHALL report an error before returning
- **AND** the resolver SHALL invoke no completion callback for that request

### Requirement: Caller-driven query progress

The resolver SHALL support caller-driven socket and timer processing for pending network queries.

#### Scenario: Reply queued before polling

- **GIVEN** an accepted pending query and its matching response queued at the resolver's socket
- **WHEN** the same caller that submitted the query resumes socket and timer processing before the query's timeout
- **THEN** the completion callback SHALL run during that processing
- **AND** the callback count before processing resumed SHALL have been zero

### Requirement: Outbound UDP question

An uncached ordinary network query SHALL use a standard DNS QUERY datagram with recursion requested and a single IN question for the submitted name and type, using the DNS message capability.

#### Scenario: Inspect the initial datagram

- **GIVEN** a configured UDP peer and an uncached name with no matching pending query
- **WHEN** the caller submits a query and drives event processing
- **THEN** the peer SHALL receive the single IN question with the requested type and a case-insensitively equivalent name
- **AND** the answer, authority and additional sections SHALL be empty

### Requirement: Transaction association

The resolver SHALL use the transaction identifier to associate a reply with a pending query and SHALL ignore an otherwise valid reply whose identifier corresponds to no pending query.

The scenarios exercise transaction identifier correlation. Full response validation includes matching endpoint addresses, the query source port, the identifier and the question name, class and type. [RFC 5452 §9.1](https://www.rfc-editor.org/rfc/rfc5452.html#section-9.1)

#### Scenario: Unassociated reply followed by a matching reply

- **GIVEN** one pending query and a responding configured peer
- **WHEN** before timeout, the caller processes an otherwise valid reply whose only difference from the subsequent valid reply is an unassociated identifier
- **THEN** no completion callback SHALL occur and the query SHALL remain pending
- **AND** processing the subsequent matching reply SHALL complete the query once

#### Scenario: Replies arrive in reverse order

- **GIVEN** two pending queries for distinct names with different caller data and no concurrent teardown
- **WHEN** the caller processes matching replies in reverse submission order before either query times out
- **THEN** each query SHALL complete once in reply processing order with its own caller data

### Requirement: Decoded response outcome

The resolver SHALL report the DNS outcome of an uncached query through its completion status and provide the decoded response for matching NOERROR and NXDOMAIN replies.

#### Scenario: Successful answer

- **GIVEN** an uncached query pending on a configured UDP peer
- **WHEN** the caller processes a matching NOERROR response containing the requested answer before timeout
- **THEN** the callback SHALL report success and supply the decoded response

#### Scenario: No data at an existing name

- **GIVEN** an uncached query pending on a configured UDP peer
- **WHEN** the caller processes a matching NOERROR response with an empty answer section and no referral before timeout
- **THEN** the callback SHALL report success and supply the decoded response with no answers

#### Scenario: Nonexistent name

- **GIVEN** an uncached query pending on a configured UDP peer
- **WHEN** the caller processes a matching NXDOMAIN response before timeout
- **THEN** the callback SHALL report a DNS name error and supply the decoded response

### Requirement: Bounded retransmission to a silent server

For one configured server, the configured transmission budget SHALL include the initial transmission. If the server stays silent, the resolver SHALL use the configured retry delay, stop sending the transaction after the budget is exhausted and complete it with a timeout and no response packet.

#### Scenario: Two-transmission budget

- **GIVEN** one silent server, a transmission budget of two and an accepted cold query
- **WHEN** the caller continues processing socket and timer events through exhaustion of the budget and the final reply wait
- **THEN** the peer SHALL observe the initial datagram and one retransmission with the same transaction identifier
- **AND** the callback SHALL report timeout exactly once without a decoded packet
- **AND** later polling SHALL emit no more transmissions for that query

### Requirement: Configured server probing

With two newly configured servers, the resolver SHALL probe both on the next uncached query. When both respond and one responds measurably faster, the resolver SHALL favor the faster server for a subsequent distinct query while the measured server state is current. Resetting that state SHALL make the next uncached query eligible for probing both again.

#### Scenario: Probe and use the faster responding server

- **GIVEN** two newly configured servers with controlled unequal reply delays, the faster server listed second
- **WHEN** the caller submits an uncached query, processes both replies, then submits a distinct uncached query before another probe is due
- **THEN** both servers SHALL receive the first query
- **AND** the first query SHALL complete exactly once
- **AND** only the faster server SHALL receive the distinct query

#### Scenario: Reset the selected server state

- **GIVEN** an active two-server configuration in which probing selected a preferred server
- **WHEN** the caller resets the server state and submits a distinct uncached query
- **THEN** both configured servers SHALL be probed again

### Requirement: Cached query completion

An unexpired matching cache entry SHALL complete a submitted query before submission returns, using the supplied caller data. The resolver SHALL report successful submission, return a null optional pending handle, and report the cached DNS outcome through the callback without a new wire query.

#### Scenario: Cache hit after a positive network response

- **GIVEN** caching enabled, one configured server, and an initially uncached query completed by a positive network response with a positive answer TTL
- **WHEN** the caller submits the same query before the cached entry expires and requests a handle
- **THEN** the callback SHALL run once before successful submission returns, with the supplied caller data and a decoded response
- **AND** the pending handle SHALL be null and no wire query SHALL be emitted

#### Scenario: Negative cache hit

- **GIVEN** an unexpired matching NXDOMAIN entry
- **WHEN** the caller submits that query and requests a handle
- **THEN** submission SHALL succeed and return a null pending handle
- **AND** the callback SHALL report DNS name error once with the decoded response before submission returns
- **AND** no wire query SHALL be emitted

### Requirement: Cache and pending query keys

The resolver SHALL scope cache reuse and pending query sharing to each resolver and to the requested name and record type. ASCII letter case SHALL be ignored. Adding a final dot to an otherwise undotted name SHALL produce a distinct cache key.

#### Scenario: Eligible and ineligible cache matches

- **GIVEN** an unexpired manually inserted A entry for an undotted name in one resolver and a separate empty resolver
- **WHEN** the caller queries the first resolver for an ASCII case variant, a different record type and a final-dot spelling, and queries the separate resolver for the original name and type
- **THEN** only the ASCII case variant in the first resolver SHALL reuse the inserted entry

### Requirement: Manual DNS cache insertion

With caching enabled, the resolver SHALL accept a decoded response for manual insertion using its first answer's owner and type, or using the question when the response has no answers. Insertion SHALL replace an existing entry with the same key. The caller SHALL be able to request either expiration by TTL or permanent retention.

#### Scenario: Answer key replaces an existing entry

- **GIVEN** an existing A cache entry and a decoded response whose first answer names that entry but whose question uses a different name
- **WHEN** the caller inserts the response and queries the first answer's name and type
- **THEN** the callback SHALL receive the newly inserted response for that key

#### Scenario: Negative insertion indexed by question

- **GIVEN** a decoded NXDOMAIN response containing a question and no answers
- **WHEN** the caller inserts the response and queries the question's name and type before the entry expires
- **THEN** the callback SHALL report the cached DNS name error without a wire query

### Requirement: Cache lifetime and disablement

The resolver SHALL make finite entries ineligible for reuse on expiration. For answer-bearing manual insertion with TTL enabled, the finite lifetime SHALL be the least of the answer record TTLs and the configured maximum TTL. Finite entries created by caching negative or empty network responses SHALL use a separately configured lifetime. A maximum TTL of zero configured before use SHALL disable cache storage.

#### Scenario: Answer TTL controls manual insertion

- **GIVEN** caching enabled, a configured server, no other pending work for the query key, answer TTLs of unequal positive lengths below the configured maximum, and a shorter Additional record TTL
- **WHEN** the caller inserts with TTL enabled and queries before and after the shortest answer TTL expires
- **THEN** a query after the Additional TTL but before the shortest answer TTL SHALL reuse the entry
- **AND** the next query after the shortest answer TTL expires SHALL use network resolution

#### Scenario: Configured maximum caps manual TTL

- **GIVEN** caching enabled, a configured server, no other pending work for the query key, and a manually inserted finite entry with every answer TTL above the configured maximum
- **WHEN** the caller queries after the configured maximum lifetime has passed
- **THEN** the expired response SHALL be ineligible for reuse

#### Scenario: Cache disabled

- **GIVEN** a fresh resolver configured with maximum TTL zero
- **WHEN** the caller completes positive and negative network queries and attempts both TTL-based and permanent manual insertion
- **THEN** both manual insertions SHALL report success
- **AND** later submissions for those keys SHALL miss the cache

### Requirement: Cache entry count

The resolver SHALL expose the count of stored cache entries. Expired entries MAY remain in that count while they are ineligible to satisfy queries.

#### Scenario: Count a stored entry

- **GIVEN** an empty enabled cache
- **WHEN** the caller inserts one response and reads the count before expiration
- **THEN** the count SHALL be one

### Requirement: Shared pending query

Subscriptions to the same name and type on one resolver SHALL share a pending DNS exchange when no cache clear or server-state reset intervenes. Each subscription SHALL have its own caller data and completion and a distinct pending handle when requested.

#### Scenario: Two subscribers receive the same exchange outcome

- **GIVEN** one configured server, an uncached name and no concurrent teardown
- **WHEN** the caller submits two queries for ASCII case variants of that name with the same type and requests a handle for each, without an intervening cache clear, server-state reset, reply or retry deadline, then processes the matching reply
- **THEN** the server SHALL receive one initial datagram
- **AND** the subscriptions SHALL have distinct pending handles
- **AND** each callback SHALL run exactly once with its own caller data

### Requirement: Query subscription cancellation

Cancelling a pending query subscription SHALL suppress its ordinary completion and leave other subscriptions eligible for completion. If notification is requested, the resolver SHALL invoke one cancellation callback with no decoded response before cancellation returns.

#### Scenario: Cancel one of two subscribers with notification

- **GIVEN** two pending subscribers sharing one exchange with no concurrent teardown
- **WHEN** the caller cancels one with notification before processing the matching reply, then processes that reply
- **THEN** the cancelled subscriber SHALL receive exactly one cancellation callback with no packet during cancellation
- **AND** the other subscriber SHALL receive exactly one callback with the ordinary result

#### Scenario: Replace the final subscriber after silent cancellation

- **GIVEN** one pending subscriber and a transaction that has yet to complete or retry, with no concurrent teardown
- **WHEN** the caller silently cancels that subscriber, immediately submits an identical query and then processes the matching response
- **THEN** the original subscriber SHALL receive no callback
- **AND** the new subscriber SHALL join the still-pending exchange and complete once without an additional initial datagram

### Requirement: Resolver destruction

Destroying a resolver SHALL release its owned resources and invalidate outstanding handles. Silent destruction SHALL suppress pending callbacks. Notifying destruction SHALL invoke each still-active pending subscription once with cancellation and no decoded response.

#### Scenario: Destroy with pending subscriptions

- **GIVEN** active pending subscriptions and no concurrent completion
- **WHEN** the caller destroys the resolver with notification enabled
- **THEN** the resolver SHALL report cancellation exactly once to each active pending subscriber with no decoded packet

#### Scenario: Submit during a destruction notification

- **GIVEN** a pending subscription with destruction notification enabled
- **WHEN** its cancellation callback attempts to submit a query to the resolver that is being destroyed
- **THEN** the submission SHALL report that the resolver is unavailable, clear the optional pending handle and invoke no completion callback for the rejected request

#### Scenario: Destroy silently

- **GIVEN** active pending subscriptions and no concurrent completion
- **WHEN** the caller destroys the resolver without notification
- **THEN** the resolver SHALL invoke no callback for those subscriptions

### Requirement: Cache clear and server reset retention

Clearing the cache SHALL discard finite entries and retain permanent manual entries. Resetting server state SHALL retain permanent manual entries and finite entries backed by answer records, while discarding finite entries whose lifetime was selected for negative, empty or system responses.

#### Scenario: Permanent insertion survives both operations

- **GIVEN** caching enabled and a permanent manually inserted answer with record TTL zero
- **WHEN** the caller clears the cache, resets server state and submits the matching query
- **THEN** the query SHALL complete from the permanent entry

#### Scenario: Finite positive and negative retention

- **GIVEN** unexpired finite entries for a manually inserted positive answer and a negative result
- **WHEN** the caller resets server state and queries both keys before those entries would otherwise expire
- **THEN** the positive entry SHALL still satisfy its query and the former negative entry SHALL be ineligible to satisfy its query

#### Scenario: Clearing finite entries

- **GIVEN** an unexpired finite positive entry
- **WHEN** the caller clears the cache and submits its matching query
- **THEN** the former finite entry SHALL be ineligible to satisfy that query

### Requirement: Pending exchanges across clear or reset

Clearing the cache or resetting server state SHALL preserve ordinary completion for subscriptions already pending. Subsequent subscriptions SHALL be isolated from those earlier exchanges, whose responses SHALL affect neither the current cache nor current server state.

#### Scenario: Earlier pending query completes without adding a cache entry

- **GIVEN** caching enabled, one configured server and an uncached pending query with no concurrent teardown
- **WHEN** the caller clears the cache or resets server state before processing a reply with a positive answer TTL, then processes it and submits the same query again
- **THEN** the prior subscriber SHALL receive its ordinary completion once
- **AND** a later submission for that key SHALL require a fresh exchange

#### Scenario: New subscriber submits before the earlier exchange completes

- **GIVEN** caching enabled, one configured server, an uncached A query pending before any retry, and two test IPv4 answers with distinct addresses and positive TTLs
- **WHEN** the caller clears the cache or resets server state, resubmits the same name and type, processes the new reply followed by the old reply before timeout, and submits the same query again before the TTLs expire
- **THEN** the server SHALL receive a separate initial datagram for the new subscriber
- **AND** each pending subscriber SHALL complete once with the address returned to its own exchange
- **AND** the final submission SHALL complete from cache with only the new exchange's address and emit no wire query

### Requirement: Service query submission

The SRV helper SHALL accept a resolver, a service-and-transport prefix ending in a dot, a base domain, a default port, caller-provided query storage, options, a callback and caller data. When a network SRV query is needed, the helper SHALL query IN SRV for the concatenation of the prefix and base domain. The helper SHALL report one aggregate outcome with the caller data.

#### Scenario: Cold service request

- **GIVEN** a configured resolver, an SRV response with a usable non-root target and no cached results or pending exchanges for the service or its target-address keys
- **WHEN** the caller submits prefix `_sample._udp.` and domain `srv.test`, requests a handle and processes the ensuing DNS exchange
- **THEN** the successful submission SHALL return a pending handle
- **AND** the peer SHALL receive an IN SRV question for `_sample._udp.srv.test`
- **AND** the callback SHALL report success once with that request's caller data and aggregate result after the required exchanges complete

#### Scenario: Fully cached service request

- **GIVEN** cached results for a successful SRV query and all target-address lookups needed by the helper
- **WHEN** the caller submits that service request and requests a handle
- **THEN** the callback SHALL run once before submission returns
- **AND** successful submission SHALL return a null pending handle and cause no wire queries

#### Scenario: Only the service response is cached

- **GIVEN** a cached SRV response with a non-root target whose required addresses are absent from both Additional data and the cache, with no pending exchange for its address key
- **WHEN** the caller submits that service request and requests a handle before processing the target reply
- **THEN** successful submission SHALL return a pending handle
- **AND** completion SHALL wait for the pending target lookup

### Requirement: Service endpoint results

The helper SHALL return each ordinary SRV target for which it obtains usable addresses, with its target name, priority, weight, advertised port and typed addresses. Targets with lower numeric priority SHALL precede those with higher numeric priority. Within a priority, the helper MAY vary the order according to record weight.

#### Scenario: Multiple usable targets at the same priority

- **GIVEN** an SRV answer with three non-root targets with usable addresses, two at the same priority and one at a higher numeric priority
- **WHEN** the caller processes the service response and any required address replies
- **THEN** the success result SHALL contain all three target entries with their respective SRV fields and addresses
- **AND** the two lower numeric priority entries SHALL appear before the third

### Requirement: Additional addresses for service targets

For IPv4-only service resolution, the helper SHALL use Additional A records whose owner matches a non-root SRV target and skip a separate A lookup for that target. IPv6-only service resolution SHALL exclude Additional A records.

#### Scenario: Additional data supplies some targets

- **GIVEN** a cold IPv4 service request with no pending exchanges for its SRV or target-address keys, and an SRV response with two non-root targets, one with matching Additional A records and one with no Additional addresses
- **WHEN** the helper processes the response and completes address resolution
- **THEN** the result SHALL include the first target's matching IPv4 addresses without a separate A query for it
- **AND** the peer SHALL receive an A query for the other target

#### Scenario: Additional data for an unrequested family

- **GIVEN** a cold IPv6-only service request with no pending exchanges for its SRV or target-address keys, and a non-root SRV target with a matching Additional A record and no Additional AAAA record
- **WHEN** the helper processes the SRV response
- **THEN** the peer SHALL receive an AAAA query for the target
- **AND** the returned target addresses SHALL exclude the Additional IPv4 address

### Requirement: Service target address family selection

For a non-root target with no Additional addresses and no cached results, the helper SHALL query A by default, A and AAAA under the dual-family option, and only AAAA under the IPv6-only option.

#### Scenario: Default family

- **GIVEN** a cold service request with default options and no pending exchanges for its SRV or target-address keys, and an SRV response with one non-root target and no Additional addresses
- **WHEN** the helper resolves that target
- **THEN** the peer SHALL receive an A query for the target and no AAAA query for it

#### Scenario: Dual-family resolution

- **GIVEN** a cold service request with the dual-family option and no pending exchanges for its SRV or target-address keys, and an SRV response with one non-root target and no Additional addresses
- **WHEN** both target address lookups return usable addresses
- **THEN** the peer SHALL have received both A and AAAA questions
- **AND** the result SHALL contain both address families in one target entry

#### Scenario: IPv6-only resolution

- **GIVEN** a cold service request with the IPv6-only option and no pending exchanges for its SRV or target-address keys, and an SRV response with one non-root target and no Additional addresses
- **WHEN** the helper resolves that target
- **THEN** the peer SHALL receive an AAAA query for the target and no A query for it

### Requirement: Base-domain fallback after initial name error

After an initial SRV NXDOMAIN reply, the helper SHALL apply the caller's IPv4 and IPv6 fallback options to the original base domain. If neither option is enabled, the helper SHALL complete with DNS name error and no result.

#### Scenario: Both fallback families enabled

- **GIVEN** a cold service request with both fallback options enabled and no pending exchanges for the SRV or base-domain address keys, with peers returning SRV NXDOMAIN, an empty successful base-domain A response and a successful base-domain AAAA answer
- **WHEN** the caller drives service resolution through completion
- **THEN** the peer SHALL receive both A and AAAA questions for the base domain
- **AND** the helper SHALL report success with one entry containing the available IPv6 addresses, the caller's default port, and zero priority and weight

#### Scenario: One fallback family enabled

- **GIVEN** a cold service request with exactly one fallback option enabled and no pending exchanges for the SRV or base-domain address keys, with the peer returning SRV NXDOMAIN and a usable address for the enabled family
- **WHEN** the caller processes the SRV reply and the peer's subsequent address reply
- **THEN** the peer SHALL receive only the base-domain address question for the enabled fallback family
- **AND** the callback SHALL report success with one entry containing the returned address of that family, the caller's default port, and zero priority and weight

#### Scenario: Fallback disabled

- **GIVEN** a cold service request with neither fallback option enabled and no pending exchanges for the SRV or base-domain address keys, with the peer returning SRV NXDOMAIN
- **WHEN** the caller processes the reply
- **THEN** the helper SHALL report DNS name error with no result
- **AND** the peer SHALL receive no base-domain address query for that request

### Requirement: Base-domain fallback after an empty SRV answer

In the compatibility profile with options set to zero, the helper SHALL attempt IPv4 resolution of the original base domain after a NOERROR response with an empty answer section and no referral.

#### Scenario: Default-options empty response

- **GIVEN** a cold service request with options set to zero and no pending exchanges for the SRV or base-domain A keys, with the peer returning NOERROR and an empty answer section without a referral
- **WHEN** the caller processes the response and continues event processing
- **THEN** the peer SHALL receive an A question for the original base domain

### Requirement: Failure of service target address resolution

For IPv4-only target address resolution, an NXDOMAIN reply to a non-root target's A lookup SHALL omit that target without triggering base-domain IPv4 fallback. If this leaves no target, the helper SHALL report the DNS name error with an empty aggregate result.

#### Scenario: Sole target fails

- **GIVEN** a cold service request with IPv4 fallback enabled, default target family selection and no pending exchanges for the SRV, target A or base-domain A keys, with a sole non-root SRV target lacking Additional addresses and a target A reply of NXDOMAIN
- **WHEN** the caller processes the target response
- **THEN** the callback SHALL report DNS name error with a present, empty result
- **AND** no base-domain address query SHALL be issued for that request

#### Scenario: Another target succeeds

- **GIVEN** a cold service request with IPv4 fallback enabled, default target family selection and no pending exchanges for the SRV, target A or base-domain A keys, with two non-root SRV targets lacking Additional addresses and A replies giving a usable address for one and NXDOMAIN for the other
- **WHEN** the caller processes both target responses
- **THEN** the callback SHALL report success with only the target that has a usable address
- **AND** no base-domain address query SHALL be issued for that request

### Requirement: Service request cancellation

With caller-provided query storage alive, explicit cancellation of a pending service request SHALL suppress its ordinary completion. If cancellation notification is requested, the helper SHALL report cancellation without a result during the cancellation call.

#### Scenario: Pending target lookup cancelled without notification

- **GIVEN** a service request with a pending target lookup, live caller-provided storage and no concurrent teardown
- **WHEN** the caller cancels without notification and continues event processing through the target transaction's termination
- **THEN** cancellation SHALL report success and the helper SHALL invoke no callback for that request

#### Scenario: Pending target lookup cancelled with notification

- **GIVEN** a service request with a pending target lookup, live caller-provided storage and no concurrent teardown
- **WHEN** the caller cancels with notification and continues event processing through the target transaction's termination
- **THEN** cancellation SHALL report success and invoke one callback with cancellation status and no result before returning
- **AND** the helper SHALL invoke no subsequent callback for that request
