# runtime-lifecycle Specification

## Purpose

This capability defines runtime startup, thread participation, common status reporting, and shared resource lifetime, including references held by timer occurrences. Its runtime and thread contracts apply to a thread-enabled profile with startup and shutdown serialized on the main thread and external runtime work ended before final shutdown.

## Requirements

### Requirement: Main thread registration at startup

In a fresh runtime lifecycle in the thread-enabled profile, successful startup on the main thread SHALL register that thread.

#### Scenario: Check registration after the first startup

- **GIVEN** a fresh runtime lifecycle in the thread-enabled profile
- **WHEN** startup succeeds on the main thread
- **THEN** the main thread SHALL be registered with the runtime

### Requirement: Balanced runtime shutdown

Each successful runtime startup SHALL create one outstanding shutdown obligation. A shutdown on the main thread that leaves a successful startup outstanding SHALL keep the runtime usable without invoking its final cleanup callbacks.

#### Scenario: Balance one of two successful startups

- **GIVEN** the main thread has successfully started the runtime twice in the same lifecycle and registered a cleanup callback
- **WHEN** the main thread shuts down the runtime once
- **THEN** runtime operations such as registering another cleanup callback SHALL still succeed under their usual preconditions
- **AND** the previously registered cleanup callback SHALL remain uninvoked

### Requirement: Final runtime cleanup

The shutdown that balances the final outstanding startup SHALL invoke cleanup callbacks on the calling thread before shutdown returns. It SHALL invoke them in reverse registration order, once per successful registration, including repeated registrations of the same callback.

#### Scenario: Invoke distinct registrations in reverse order

- **GIVEN** one successful startup is outstanding and the main thread has successfully registered callbacks in the order A, B
- **WHEN** the main thread shuts down the runtime
- **THEN** the shutdown SHALL invoke exactly two callbacks in the order B, A, each on the main thread before shutdown returns

#### Scenario: Invoke both registrations of the same callback

- **GIVEN** one successful startup is outstanding and the main thread has successfully registered callbacks in the order C, A, C
- **WHEN** the main thread shuts down the runtime
- **THEN** the shutdown SHALL invoke exactly three callbacks in the order C, A, C, each on the main thread before shutdown returns

### Requirement: Cleanup registration lifetime

Successful startup after final runtime shutdown SHALL begin a new lifecycle without carrying forward cleanup registrations from the previous lifecycle.

#### Scenario: Shut down a fresh lifecycle

- **GIVEN** final shutdown invoked the previous lifecycle's registered callback
- **WHEN** the main thread starts the runtime successfully again, successfully registers a different callback, and performs final shutdown
- **THEN** the new shutdown SHALL invoke the new callback once and SHALL NOT invoke the previous callback again

### Requirement: Worker self-registration

In an initialized thread-enabled runtime, a worker created by the application through the host thread API SHALL start unregistered. Successful self-registration SHALL return an identity that matches the worker's queryable current identity and differs from the main thread's identity. The supplied registration name SHALL be queryable. If the interface requires caller-owned registration storage, the caller SHALL keep it live throughout the host thread's lifetime.

#### Scenario: Register an operating-system worker

- **GIVEN** the main thread has initialized the runtime and recorded its identity
- **WHEN** a worker created by the application through the host thread API checks its registration state, registers itself with a supplied name, and queries its current identity and name, with any required caller-owned registration storage kept live through worker exit
- **THEN** its initial state SHALL be unregistered
- **AND** its queried identity SHALL equal the identity returned by self-registration and differ from the main thread's identity
- **AND** its queried name SHALL equal the supplied name
- **AND** the main thread's registration SHALL remain unchanged

### Requirement: Worker self-unregistration

Successful self-unregistration SHALL leave the host worker running and make it unregistered. The same live worker SHALL be able to register itself again. Self-unregistration and subsequent self-registration SHALL preserve the main thread's registration.

#### Scenario: Unregister and register the same worker again

- **GIVEN** a worker created by the application through the host thread API is registered in the initialized thread-enabled runtime
- **WHEN** the worker successfully unregisters itself, checks its state, and successfully registers itself again, keeping any required caller-owned storage for each registration live through worker exit
- **THEN** the worker SHALL be unregistered at the intermediate check
- **AND** the same live worker's queried current identity SHALL equal the identity returned by the new self-registration
- **AND** the main thread's registration SHALL remain unchanged

### Requirement: Common status descriptions

With status descriptions enabled, the common formatter SHALL produce descriptions for successful operation, recognized runtime statuses, and native operating-system statuses encoded in the runtime status domain. It SHALL produce a generic description for an unrecognized status.

#### Scenario: Describe statuses from supported sources

- **GIVEN** an initialized runtime with status descriptions enabled
- **WHEN** the caller requests descriptions for success, a recognized runtime error, and a valid native operating-system error encoded in the runtime status domain
- **THEN** each result SHALL describe the supplied status

#### Scenario: Describe an unrecognized status

- **GIVEN** an initialized runtime with status descriptions enabled and a status unrecognized by the runtime and its registered components
- **WHEN** the caller requests its description
- **THEN** the formatter SHALL return a generic description for that status

### Requirement: Bounded status description length

With status descriptions enabled, if the formatter offers a NUL-terminated caller-buffer interface, a positive capacity C SHALL count bytes including the terminator. The formatter SHALL write the longest byte prefix of the full description that fits in C minus one bytes, append a NUL byte, and report the prefix byte count as the smaller of the full description byte count and C minus one. It SHALL NOT write beyond C bytes.

#### Scenario: Compare bounded results against an ample-capacity reference

- **GIVEN** status descriptions are enabled and the caller has the complete description of each representative status from an ample-capacity call
- **AND** the statuses represent success, a known runtime status, an encoded native error, an unknown status, a known configured component status, and a converted protocol status
- **WHEN** the caller formats each status with capacities of one, two, and eight bytes in live destinations with guard bytes after the declared capacity
- **THEN** each result SHALL contain the longest prefix from the corresponding complete description that fits with one byte reserved for a NUL terminator
- **AND** its returned length SHALL equal that prefix's byte count, excluding the terminator
- **AND** at capacity one, the result SHALL contain only a NUL byte and the length SHALL be zero
- **AND** the guard bytes after each declared capacity SHALL keep their original values

### Requirement: Component status availability

With status descriptions enabled, successful utility component initialization and successful SIP endpoint creation SHALL each enable the common formatter to produce component-specific descriptions for that component's recognized statuses in the current runtime lifecycle.

#### Scenario: Observe component descriptions at each stage of serial setup

- **GIVEN** a fresh initialized runtime with status descriptions enabled and a representative recognized status for each component
- **WHEN** the caller formats both statuses before setup, after initializing the utility component and after creating a valid SIP endpoint with a live allocation context
- **THEN** both statuses SHALL receive generic descriptions before setup
- **AND** after utility initialization the utility status SHALL receive a component-specific description and the SIP status SHALL receive a generic description
- **AND** after SIP endpoint creation both statuses SHALL receive component-specific descriptions

### Requirement: Lifetime of component status availability

Once enabled, component-specific descriptions SHALL remain available across intermediate runtime shutdown. SIP descriptions SHALL remain available after destruction of the endpoint that enabled them. With status descriptions enabled in a fresh lifecycle, the formatter SHALL return generic descriptions for previously configured component statuses until the relevant setup enables their component-specific descriptions again.

#### Scenario: Format statuses after endpoint destruction and intermediate shutdown

- **GIVEN** status descriptions are enabled, two successful startups remain outstanding, and the utility component and a SIP endpoint have been set up successfully
- **WHEN** the caller destroys that endpoint, formats a recognized SIP status, balances one startup on the main thread, and then formats a recognized status for each component
- **THEN** the SIP status after endpoint destruction SHALL still receive its component-specific description
- **AND** after intermediate shutdown each component's recognized status SHALL still receive its component-specific description

#### Scenario: Format statuses in a fresh lifecycle

- **GIVEN** status descriptions are enabled and the prior lifecycle enabled both components' descriptions and has completed final shutdown
- **WHEN** the main thread starts a fresh lifecycle and the caller requests descriptions for the previously enabled statuses before and after the relevant component setup
- **THEN** the formatter SHALL return generic descriptions for the previously enabled statuses before that setup
- **AND** after the setup succeeds, the descriptions SHALL be available for that component's recognized statuses

### Requirement: Initial shared resource reference count

A newly created shared resource SHALL have zero retained references. Each successful retain SHALL add one reference.

#### Scenario: Retain a new shared resource

- **GIVEN** a newly created shared resource
- **WHEN** the caller observes its reference count and then successfully retains one reference
- **THEN** the initial count SHALL be zero
- **AND** the count after the retain SHALL be one

### Requirement: Finalization on last reference release

Releasing an owned reference SHALL drop that reference. A release that leaves another reference outstanding SHALL report ordinary success without starting finalization. A release of the last reference SHALL finalize the resource and report finalization before returning.

#### Scenario: Release two independently retained references in sequence

- **GIVEN** a shared resource with exactly two retained references and a cleanup handler
- **WHEN** the caller releases one retained reference and then the other
- **THEN** the first release SHALL report ordinary success without invoking the handler
- **AND** the last release SHALL invoke the handler and report that the resource was finalized

### Requirement: Shared resource cleanup handlers

Finalization SHALL invoke each still-registered cleanup handler once with its associated context. A successfully removed handler SHALL be excluded.

#### Scenario: Remove one of several registered handlers

- **GIVEN** a live shared resource with one retained reference and three registered cleanup handlers with distinct contexts
- **WHEN** the caller successfully removes one handler and releases the last retained reference
- **THEN** each of the two remaining handlers SHALL run exactly once with its registered context
- **AND** the removed handler SHALL NOT run

### Requirement: Concurrent release of the last two references

With thread participation enabled, two registered callers holding the last two independently owned references to a shared resource SHALL be able to release them concurrently. Together the calls SHALL yield one ordinary success and one finalization result, and the cleanup handlers SHALL run once per still-registered handler.

#### Scenario: Release independent references from two threads

- **GIVEN** two registered callers each own one of the resource's only two retained references, a cleanup handler is registered, and caller-owned storage needed by the releases and handler remains live through completion
- **WHEN** a caller-controlled barrier lets both callers release their own reference and both releases return
- **THEN** one release SHALL report ordinary success and the other SHALL report finalization
- **AND** the cleanup handler SHALL have run exactly once

### Requirement: Reference held by a synchronized acquisition

Successful acquisition of a shared resource for synchronized use SHALL temporarily retain one reference until the acquisition is released. Releasing the acquisition SHALL drop that reference and, if it was the last reference, finalize the resource and report that it is gone.

#### Scenario: Acquire and release while an independent reference remains

- **GIVEN** a shared resource has one retained reference and a cleanup handler
- **WHEN** the caller successfully acquires it for synchronized use and then releases the acquisition
- **THEN** the count SHALL be two during the acquisition and one after its release
- **AND** the cleanup handler SHALL remain uninvoked

#### Scenario: Release the acquisition as the last reference

- **GIVEN** the resource has been successfully acquired for synchronized use, only the acquisition's reference remains, and a cleanup handler records completion in a live record independent of the resource
- **WHEN** the caller releases the acquisition
- **THEN** the record SHALL show cleanup completed when the release returns
- **AND** the release SHALL report that the resource is gone

### Requirement: Reference held by a scheduled occurrence

Successfully scheduling a timer occurrence with a shared resource association SHALL add one retained reference to that resource for the occurrence.

#### Scenario: Associate an inactive timer entry with a resource

- **GIVEN** an inactive timer entry, an initialized scheduler, and a live shared resource with a known reference count
- **WHEN** the caller successfully schedules the entry with a valid delay and associates the resource
- **THEN** the associated resource's reference count SHALL increase by one

### Requirement: Preservation of a pending occurrence's resource association

A rejected duplicate schedule of a pending timer entry SHALL preserve the pending occurrence's resource association and leave the reference counts of both the existing and proposed resources unchanged.

#### Scenario: Try to replace the resource of a pending occurrence

- **GIVEN** a pending entry has an associated resource and the caller holds one independent reference to that resource and one to a second resource
- **AND** both reference counts are known and the caller keeps those independent references through the final count check
- **WHEN** the caller tries to schedule the same entry again with the second resource
- **THEN** the rejection SHALL leave both reference counts unchanged
- **AND** subsequent cancellation on the owning scheduler SHALL release the occurrence's reference from the original resource and leave the second resource's count unchanged

### Requirement: Reference release on pending timer cancellation

Cancellation that removes a pending associated occurrence SHALL release its reference before cancellation returns. If the occurrence held the last reference, finalization SHALL complete before successful cancellation returns.

#### Scenario: Cancel while another resource reference remains

- **GIVEN** the scheduler's only pending occurrence holds a reference and its associated resource has exactly one other retained reference
- **WHEN** the caller cancels that occurrence on its owning scheduler
- **THEN** cancellation SHALL remove the occurrence
- **AND** the resource SHALL have one retained reference when cancellation returns

#### Scenario: Cancel a due occurrence before dispatch on separate threads

- **GIVEN** scheduler synchronization is enabled, both callers are registered, and the scheduler, entry, and any caller-owned storage remain live through both operations
- **AND** the only pending occurrence is due, holds the resource's last reference, and has an expiry callback that records delivery
- **AND** the resource has a registered cleanup handler that records completion
- **WHEN** the cancelling caller cancels the occurrence on its owning scheduler while a caller-controlled barrier prevents the polling caller from polling until after cancellation returns
- **THEN** cancellation SHALL report one removal and the registered resource cleanup handler SHALL have finished before cancellation returns
- **AND** a subsequent poll with a positive polling limit SHALL NOT dispatch the removed occurrence

### Requirement: Cancellation after expiry callback entry

With scheduler synchronization enabled, if the sole occurrence's expiry callback is paused after entry and no caller changes the set of pending entries, cancellation by a different registered caller SHALL return while the callback remains paused and report that no pending occurrence was removed.

#### Scenario: Cancel while another caller delivers expiry

- **GIVEN** an associated occurrence was the only pending occurrence and was due when polling began on a synchronized scheduler, both callers are registered, and caller-owned storage remains live through both operations
- **AND** a poll with a positive limit has entered the occurrence's callback, which signals entry and waits on a caller-controlled barrier without scheduling the entry again
- **WHEN** the other caller cancels the entry after the entry signal, keeping the gate closed until cancellation returns and making no other changes to the scheduler or entry
- **THEN** cancellation SHALL return before the gate opens and report that no pending occurrence was removed

### Requirement: No repeat delivery during a concurrent poll

With scheduler synchronization enabled, if the sole occurrence's expiry callback is paused after entry and no caller changes the set of pending entries, a second registered caller's poll SHALL return while the callback remains paused. It SHALL process zero occurrences and SHALL NOT deliver the same occurrence again.

#### Scenario: Poll while the only occurrence's callback is paused

- **GIVEN** the scheduler's only pending occurrence was due, had an associated resource, and was taken for delivery by a registered caller's poll with a positive polling limit
- **AND** synchronization is enabled, caller-owned storage remains live, and the callback signals entry and waits on a caller-controlled barrier without scheduling another occurrence
- **WHEN** a second registered caller polls the same scheduler with a positive polling limit after that signal, keeping the gate closed until the second poll returns and making no other changes to the scheduler or entry
- **THEN** the second poll SHALL return before the gate opens and report zero processed occurrences
- **AND** the original occurrence's callback SHALL have been entered only once

### Requirement: Reference lifetime during timer expiry delivery

An associated occurrence taken for dispatch on a synchronized scheduler SHALL retain its resource throughout the expiry callback. The delivering poll SHALL release that reference after the callback returns and before the poll returns. If the reference was the last one, finalization SHALL complete within that interval.

#### Scenario: Finalize the resource within its delivering poll

- **GIVEN** a synchronized scheduler's only pending occurrence is due, holds the resource's last reference, and has an expiry callback that signals entry, waits on a caller-controlled barrier, and records completion immediately before it returns
- **AND** a resource cleanup handler records its entry and completion in a live record independent of the resource, and any caller-owned storage remains live through the poll
- **WHEN** a registered caller polls with a positive polling limit, the observer waits for callback entry and checks the finalization record while the callback is paused, and the observer then permits the callback to return
- **THEN** the cleanup handler SHALL remain uninvoked while the callback is paused
- **AND** the cleanup entry record SHALL follow the callback completion record and the cleanup completion record SHALL precede the delivering poll's return

### Requirement: Destruction of an idle scheduler with caller-owned synchronization

An empty scheduler with no operations or callbacks in flight SHALL be destroyable. A live synchronization resource configured as caller-owned SHALL remain usable by the caller after scheduler destruction.

#### Scenario: Use caller-owned synchronization after idle scheduler destruction

- **GIVEN** an empty scheduler configured with a live caller-owned synchronization resource and with no operations or callbacks in flight
- **WHEN** the caller destroys the scheduler and then uses the synchronization resource
- **THEN** scheduler destruction SHALL succeed
- **AND** the caller SHALL still be able to use the synchronization resource

### Requirement: Independent associations when a callback rearms its entry

When an expiry callback successfully schedules its entry again with a different associated resource, each occurrence SHALL own a separate reference. The delivering poll SHALL release the original reference before it returns. The new occurrence SHALL hold its reference until its own cancellation or delivery.

#### Scenario: Cancel the new occurrence after the original poll returns

- **GIVEN** a synchronized scheduler with a polling limit of one has a single due occurrence holding the last reference to the original resource
- **AND** a different resource has exactly one retained reference, owned by the caller, and each resource has a cleanup handler that records completion
- **AND** the polling limit remains one and any caller-owned storage remains live through delivery and cancellation
- **WHEN** a registered caller polls and the expiry callback successfully schedules the same entry with zero delay and the different resource, with no other changes to the scheduler, entry, or reference ownership
- **THEN** by the time the original poll returns, the original resource SHALL have been finalized exactly once and the different resource SHALL have two retained references
- **AND** the new occurrence SHALL still hold its reference to the different resource at that point
- **WHEN** the caller subsequently cancels the new occurrence on the owning scheduler
- **THEN** the different resource SHALL have one retained reference and its cleanup handler SHALL remain uninvoked
