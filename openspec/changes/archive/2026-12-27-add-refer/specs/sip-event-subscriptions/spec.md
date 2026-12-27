## ADDED Requirements

### Requirement: Seed an implicit refer usage from REFER

The event framework SHALL support an implicit refer usage starting with REFER, with native attempt admission, callback ownership and branch timers. The usage SHALL accept a matching early NOTIFY. It SHALL retain the REFER CSeq for SUBSCRIBE independently of optional omission on the first usage's NOTIFY. A REFER response SHALL report transaction acceptance without applying an Expires grant.

#### Scenario: Preserve the report and subscription identifiers

- **WHEN** a first matching refer NOTIFY omits its ID before the REFER response
- **THEN** the usage SHALL be able to accept it and a subsequent SUBSCRIBE SHALL include the REFER CSeq

#### Scenario: Apply a negotiated SUBSCRIBE refresh grant

- **WHEN** a refer usage receives a successful refresh SUBSCRIBE response and its matching NOTIFY in either order
- **THEN** the SUBSCRIBE grant SHALL set the renewal interval and the NOTIFY MAY shorten its effective deadline

### Requirement: Refuse implicit refer subscriptions without an existing usage

An implicit-only refer package SHALL decline an otherwise valid SUBSCRIBE that matches no live refer subscription with 403. It SHALL create no new notifier or confirmation in this case.

#### Scenario: Refuse a different refer Event ID

- **WHEN** a SUBSCRIBE names refer with an ID that identifies no live usage on the dialog
- **THEN** the event framework SHALL respond 403 without changing any other usage
