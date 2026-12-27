# timer-scheduling Specification

## Purpose
Define bounded one-shot timers with relative monotonic deadlines and automatic delivery.

## Requirements

### Requirement: Relative timer admission

A new entry SHALL be inactive. A successful schedule SHALL make an inactive entry pending at the admission time plus the supplied relative delay. A duplicate schedule on either the same scheduler or a different scheduler SHALL leave the original occurrence and pending counts intact.

#### Scenario: Schedule two separate entries and reject duplicates (handoff timer-scheduling 1–3, 5)

- **WHEN** a caller schedules an inactive entry and later schedules a second entry
- **THEN** each SHALL have its own relative deadline and pending state
- **AND** duplicate requests SHALL preserve the existing deadlines and pending counts

### Requirement: Automatic one-shot delivery

The scheduler SHALL make due work eligible automatically and SHALL claim and deliver each occurrence at most once and only after its deadline. At claim it SHALL make the expired occurrence inactive. An entry SHALL be reusable after cancellation or claim, including from its callback.

#### Scenario: Deliver without an application poll (handoff timer-scheduling 4, 6–8, 11)

- **WHEN** time reaches an occurrence's deadline or an entry is scheduled with zero delay
- **THEN** delivery SHALL become eligible without another application call
- **AND** the occurrence SHALL remain cancellable until dispatch claims it
- **AND** rearming from a callback SHALL create a separate occurrence without recursively delivering it

### Requirement: Timer cancellation

The owning scheduler SHALL allow cancellation of an unclaimed occurrence before or after its deadline and remove it from the pending set. Cancellation of an inactive entry or a foreign occurrence SHALL report no removal.

#### Scenario: Cancel a due occurrence while workers are occupied (handoff timer-scheduling 9–10)

- **WHEN** the caller cancels an unclaimed occurrence before a worker can take it
- **THEN** cancellation SHALL remove it and prevent future delivery
- **AND** a later cancellation of the same inactive entry SHALL report no removal

### Requirement: Bounded deadline priority

The scheduler SHALL bound pending work and dispatch concurrency. A dispatch slot SHALL claim the dispatchable occurrence with the earliest due deadline. An entry rearmed while its previous callback is running SHALL become dispatchable after that callback and its resource release finish. Related callbacks SHALL remain serialized.

#### Scenario: Backlog with deadlines submitted out of order (handoff timer-scheduling 12–16)

- **WHEN** a dispatch slot is occupied and two entries with different deadlines become due
- **THEN** the scheduler SHALL select the earlier eligible occurrence as a slot frees
- **AND** a blocked rearm SHALL preserve its pending state without preventing unrelated delivery

### Requirement: Deadline queries and shutdown

The scheduler SHALL expose the earliest deadline or remaining relative delay for pending occurrences, distinguishing a zero due delay from the absence of pending entries. Shutdown SHALL stop admission, cancel unclaimed work and wait for claimed callbacks and release obligations.

#### Scenario: Observe future, due and empty states (handoff timer-scheduling 17–18)

- **WHEN** a caller checks the next deadline and remaining delay before eligibility, after eligibility but before claim, and after the scheduler drains
- **THEN** the results SHALL distinguish a positive duration, a due duration of zero and explicit absence
