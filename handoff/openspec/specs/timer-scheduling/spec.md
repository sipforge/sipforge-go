# timer-scheduling Specification

## Purpose

This capability defines one-shot timer scheduling for a single thread operating initialized schedulers serially. It covers initialized timer entries with valid expiry callbacks, representable nonnegative relative delays, and poll-driven callback delivery.

## Requirements

### Requirement: Initial timer state

A newly initialized timer entry SHALL be inactive.

#### Scenario: Initialize an entry
- **WHEN** a caller initializes a timer entry
- **THEN** the entry SHALL be inactive

### Requirement: Relative-delay scheduling

The scheduler SHALL accept an inactive entry for scheduling with a valid relative delay. Each successful schedule creates one occurrence. It SHALL make the entry pending and increase the scheduler's pending count by one.

#### Scenario: Schedule an inactive entry
- **GIVEN** an inactive entry and a scheduler with a known pending count
- **WHEN** the caller schedules the entry with a valid positive relative delay
- **THEN** scheduling SHALL succeed and the entry SHALL be pending
- **AND** the scheduler's pending count SHALL increase by one

#### Scenario: Schedule another entry independently
- **GIVEN** one entry pending on the scheduler and a different inactive entry
- **WHEN** the caller schedules the inactive entry with a valid delay
- **THEN** scheduling SHALL succeed and both entries SHALL be pending
- **AND** the scheduler's pending count SHALL be two

### Requirement: Relative deadline reference

The scheduler SHALL set a new occurrence's deadline to the scheduling time plus the requested delay, measured on the scheduler's time base.

#### Scenario: Query a relative deadline before the first poll
- **GIVEN** an empty scheduler and an inactive entry initialized more than the requested positive delay ago
- **WHEN** the caller schedules the entry and queries the earliest deadline before polling
- **THEN** the reported deadline SHALL fall between the times immediately before and immediately after scheduling, each shifted forward by the requested delay on the scheduler's time base

### Requirement: Zero-delay eligibility

The scheduler SHALL accept zero as a relative delay for an inactive entry and SHALL treat that occurrence as due on the next poll if it remains pending.

#### Scenario: Poll after scheduling with zero delay
- **GIVEN** the scheduler is empty, the polling limit is positive and the entry's callback only records delivery
- **WHEN** the caller schedules an inactive entry with zero delay and then polls the scheduler
- **THEN** scheduling SHALL succeed
- **AND** that poll SHALL dispatch the entry's callback

### Requirement: Rejection of duplicate schedules

A scheduling request for an already pending entry SHALL report rejection, whether submitted to its owning scheduler or to a different scheduler. The rejection SHALL preserve the original schedule, its deadline and the pending counts of the schedulers involved.

#### Scenario: Schedule a pending entry again on its owner
- **GIVEN** an entry is the only pending entry on its owning scheduler, which has a positive polling limit, and its deadline is in the future
- **AND** the entry's callback only records delivery
- **WHEN** the caller tries to schedule the entry again on the owning scheduler with a different delay
- **THEN** the request SHALL report rejection
- **AND** the pending count and reported deadline SHALL be unchanged
- **AND** after the original deadline, a poll of the owning scheduler SHALL deliver the original callback

#### Scenario: Schedule a pending entry on a different scheduler
- **GIVEN** an entry is the only pending entry on its owning scheduler, which has a positive polling limit, its deadline is in the future and a second scheduler is empty
- **AND** the entry's callback only records delivery
- **WHEN** the caller tries to schedule the entry on the second scheduler
- **THEN** the request SHALL report rejection
- **AND** the owning scheduler SHALL retain its pending count and reported deadline
- **AND** the second scheduler SHALL remain empty
- **AND** after the original deadline, a poll of the owning scheduler SHALL deliver the original callback

### Requirement: Pending state after the deadline

A pending entry SHALL remain pending after its deadline elapses until a poll processes that occurrence or the caller cancels it.

#### Scenario: Deadline elapses between polls
- **GIVEN** an entry has been scheduled with a positive delay
- **WHEN** the deadline elapses with no intervening poll or cancellation
- **THEN** the entry SHALL still be pending and included in the pending count
- **AND** the callback SHALL remain undispatched

### Requirement: No expiry before the deadline

A poll SHALL dispatch an entry's callback only once its deadline has been reached.

#### Scenario: Poll completes before the deadline
- **GIVEN** the scheduler's only pending entry has a future deadline and its callback only records delivery
- **WHEN** the caller polls the scheduler and the entire poll occurs before that deadline
- **THEN** the poll SHALL leave that entry pending without dispatching its callback

### Requirement: One-shot expiry callback

When a poll processes a due occurrence, the scheduler SHALL invoke its callback synchronously within the poll, with the owning scheduler and the expired entry. The entry SHALL be inactive at callback entry. Each successful schedule SHALL result in at most one callback delivery.

#### Scenario: Process a due occurrence
- **GIVEN** a due entry is the only pending entry on a scheduler with a positive polling limit
- **AND** the callback only records the delivery, its arguments and the entry's state
- **WHEN** the caller polls the scheduler
- **THEN** the callback SHALL receive that scheduler and the expired entry
- **AND** the entry SHALL be inactive at callback entry
- **AND** the poll SHALL return only after the callback returns

#### Scenario: Poll repeatedly after one delivery
- **GIVEN** a poll delivered the callback for the only pending occurrence with a positive polling limit
- **AND** the callback only recorded delivery
- **WHEN** the caller polls again with that limit and without otherwise modifying the scheduler or entry between polls
- **THEN** the callback SHALL not be delivered again for that occurrence

### Requirement: Cancellation of a pending entry

Cancellation on the owning scheduler SHALL remove the pending occurrence, make the entry inactive, decrease the pending count by one and report that one timer was removed. The cancelled occurrence SHALL produce no callback.

#### Scenario: Cancel before the deadline
- **GIVEN** the scheduler's only pending entry has a future deadline, its callback only records delivery and the polling limit is positive
- **WHEN** the caller cancels the entry on its owning scheduler
- **THEN** cancellation SHALL report that one timer was removed
- **AND** the pending count SHALL decrease by one and the entry SHALL be inactive
- **AND** a later poll after the original deadline SHALL not deliver the cancelled occurrence's callback

#### Scenario: Cancel after the deadline
- **GIVEN** the scheduler's only pending entry has an elapsed deadline, its callback only records delivery and the polling limit is positive
- **WHEN** the caller cancels the entry on its owning scheduler and then polls that scheduler
- **THEN** cancellation SHALL report that one timer was removed
- **AND** the pending count SHALL decrease by one at cancellation and the entry SHALL be inactive
- **AND** the poll SHALL not deliver the cancelled occurrence's callback

### Requirement: Cancellation of an inactive entry

Cancellation of an inactive entry SHALL report that no timer was removed.

#### Scenario: Cancel a newly initialized entry
- **GIVEN** an initialized entry is inactive
- **WHEN** the caller cancels the entry
- **THEN** cancellation SHALL report that no timer was removed

### Requirement: Timer entry reuse

An entry SHALL be eligible for a new schedule after cancellation or expiry, including from its own expiry callback. Each successful reuse SHALL create a separate occurrence.

#### Scenario: Schedule an entry again after cancellation
- **GIVEN** the caller has cancelled a pending entry on its owning scheduler
- **WHEN** the caller schedules the entry again with a valid delay
- **THEN** scheduling SHALL succeed and the entry SHALL be pending for the new occurrence

#### Scenario: Schedule an entry again after an expiry poll
- **GIVEN** a poll processed an entry's expiry and the callback only recorded delivery
- **WHEN** the caller schedules the entry again with a valid delay
- **THEN** scheduling SHALL succeed and the entry SHALL be pending for the new occurrence

#### Scenario: Schedule an entry again from its expiry callback
- **GIVEN** a due entry is the only pending entry and the scheduler's polling limit is one
- **AND** the callback schedules the same entry again with zero delay on its first delivery and only records delivery on its second
- **WHEN** the caller polls twice with the same limit and without otherwise modifying the scheduler or entry between polls
- **THEN** that schedule SHALL succeed and the new occurrence SHALL remain pending when the first poll returns
- **AND** the second poll SHALL deliver the callback for the new occurrence and leave the scheduler empty

### Requirement: Poll processing count

Each poll SHALL report the number of timer occurrences it processed during that call.

#### Scenario: Poll an empty scheduler
- **GIVEN** the scheduler has no pending entries
- **WHEN** the caller polls the scheduler
- **THEN** the processed count SHALL be zero

#### Scenario: Poll with one due occurrence
- **GIVEN** the scheduler's only pending occurrence is due, its callback only records delivery and the polling limit is positive
- **WHEN** the caller polls the scheduler
- **THEN** the poll SHALL process the occurrence and report a processed count of one

### Requirement: Configured polling limit

A configured polling limit SHALL bound the number of occurrences processed in one poll, including occurrences scheduled from callbacks. A due occurrence left pending at that limit SHALL remain eligible for a subsequent poll.

#### Scenario: Poll with more due entries than the limit
- **GIVEN** the scheduler has exactly two pending entries with distinct elapsed deadlines, their callbacks only record delivery and the polling limit is one
- **WHEN** the caller polls twice with the same limit and without otherwise modifying the scheduler or entries between polls
- **THEN** the first poll SHALL report one processed occurrence and leave one due entry pending
- **AND** the second poll SHALL process the remaining due entry

#### Scenario: A callback schedules another due occurrence
- **GIVEN** a due entry is the only pending entry and the polling limit is one
- **WHEN** the caller polls and that entry's callback successfully schedules a zero-delay occurrence
- **THEN** the poll SHALL report one processed occurrence and leave the new occurrence pending

#### Scenario: Poll with a zero limit
- **GIVEN** the scheduler has exactly two pending entries with distinct elapsed deadlines, their callbacks only record delivery and the polling limit is zero
- **WHEN** the caller polls the scheduler
- **THEN** the poll SHALL report zero processed occurrences
- **AND** all due entries SHALL remain pending without dispatching their callbacks

### Requirement: Previous polling limit

Changing the polling limit SHALL return the previous limit.

#### Scenario: Change a known polling limit
- **GIVEN** a scheduler has a configured polling limit of one
- **WHEN** the caller changes that limit to two
- **THEN** the operation SHALL return one as the previous limit

### Requirement: Processing all due entries within the limit

When all pending entries are due at the start of a poll, the polling limit remains constant and callbacks only record delivery, the poll SHALL process exactly the smaller of the pending count and the configured limit.

#### Scenario: Three due entries with a limit of two
- **GIVEN** the scheduler has exactly three pending entries with distinct elapsed deadlines, scheduled in order from latest deadline to earliest
- **AND** their callbacks only record delivery and the polling limit is two
- **WHEN** the caller polls twice with that limit, requests the remaining delay on both polls and makes no other changes to the scheduler or entries between polls
- **THEN** the first poll SHALL deliver the callbacks for the two earliest deadlines in deadline order and report a processed count of two
- **AND** the first poll SHALL leave only the entry with the latest deadline pending and report a remaining delay of zero
- **AND** the second poll SHALL deliver the remaining entry's callback, report a processed count of one and leave the scheduler empty
- **AND** the second poll SHALL report the absence of a next pending deadline

#### Scenario: Two due entries with a limit of two
- **GIVEN** the scheduler has exactly two pending entries with distinct elapsed deadlines, scheduled in order from latest deadline to earliest
- **AND** their callbacks only record delivery and the polling limit is two
- **WHEN** the caller polls twice with that limit and makes no other changes to the scheduler or entries between polls
- **THEN** the first poll SHALL deliver both callbacks in deadline order, report a processed count of two and leave the scheduler empty
- **AND** the second poll SHALL report a processed count of zero

### Requirement: Deadline priority in a limited poll

When due entries have distinct deadlines and the polling limit admits only some of them, the poll SHALL process the earliest deadlines first. When all pending entries are due, their deadlines are distinct, the limit remains constant and callbacks only record delivery, the poll SHALL dispatch the callbacks it processes in ascending deadline order.

#### Scenario: Process the earlier of two due entries
- **GIVEN** the scheduler has exactly two pending entries with distinct elapsed deadlines, their callbacks only record delivery and the polling limit is one
- **WHEN** the caller polls the scheduler
- **THEN** the poll SHALL deliver the callback for the entry with the earlier deadline
- **AND** the entry with the later deadline SHALL remain pending

### Requirement: Earliest pending deadline

For pending entries with distinct deadlines, the earliest-deadline query SHALL report the minimum pending deadline. With no pending entries, it SHALL report absence and leave a supplied deadline destination unchanged.

#### Scenario: Query among distinct pending deadlines
- **GIVEN** two entries are pending with distinct deadlines
- **WHEN** the caller queries the earliest deadline
- **THEN** the query SHALL report the earlier deadline

#### Scenario: Query an empty scheduler
- **GIVEN** the scheduler has no pending entries and the caller has supplied a deadline destination with a known value
- **WHEN** the caller queries the earliest deadline
- **THEN** the query SHALL report the absence of a pending deadline
- **AND** the supplied destination SHALL retain its known value

### Requirement: Optional remaining delay from polling

A poll SHALL accept an optional remaining-delay output. When requested, the poll SHALL report the remaining delay to the earliest pending deadline after processing, zero if an entry remains due, or absence if no entries remain pending.

#### Scenario: A future deadline remains after polling
- **GIVEN** the scheduler has exactly two pending entries with distinct future deadlines and their callbacks only record delivery
- **WHEN** the caller requests the remaining delay and polls, with the entire poll occurring before both deadlines
- **THEN** the poll SHALL report the remaining delay to the earlier deadline

#### Scenario: A due entry remains after polling
- **GIVEN** the scheduler has exactly two pending entries with distinct elapsed deadlines, their callbacks only record delivery and the polling limit is one
- **WHEN** the caller polls and requests the remaining delay
- **THEN** the poll SHALL leave a due entry pending and report a remaining delay of zero

#### Scenario: No entry remains after polling
- **GIVEN** the scheduler's only pending entry is due, its callback only records delivery and the polling limit is positive
- **WHEN** the caller polls and requests the remaining delay
- **THEN** the poll SHALL report the absence of a next pending deadline

#### Scenario: Poll without requesting the remaining delay
- **GIVEN** the scheduler's only pending entry is due, its callback only records delivery and the polling limit is positive
- **WHEN** the caller polls without supplying a remaining-delay output
- **THEN** the poll SHALL dispatch the entry's callback and report a processed count of one
