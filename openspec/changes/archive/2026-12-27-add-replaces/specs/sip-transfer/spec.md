## ADDED Requirements

### Requirement: Enable the Replaces extension

An endpoint that enables Replaces SHALL advertise the replaces Supported option. Header operations SHALL expose one case-preserved Call-ID, one to-tag, one from-tag, an optional early-only flag and complete extension parameters.

#### Scenario: Preserve an extension parameter on a round trip

- **WHEN** a caller parses and renders a Replaces value with mixed-case identifiers, early-only and a quoted generic parameter
- **THEN** the identifiers, flag and parameter SHALL remain available with their original spelling

### Requirement: Refuse malformed and incompatible replacement requests

Replaces SHALL require one valid value on INVITE. Duplicate fields, invalid parameter cardinality, Replaces on a different method and simultaneous Join SHALL receive 400 when enabled and a SIP response is permissible. A malformed CANCEL SHALL leave the original INVITE unaffected. Verification of an ordinary INVITE SHALL succeed with no selected dialog.

#### Scenario: Receive contradictory call control fields

- **WHEN** an INVITE carries both Replaces and Join
- **THEN** the enabled endpoint SHALL use a 400 response

### Requirement: Respect replacement dialog state and direction

A unique matching confirmed INVITE dialog SHALL be eligible unless early-only is present, in which case return 486. An early dialog SHALL be eligible at its local originator. The other end SHALL return 481. A caller preparing replacement for a known early dialog SHALL select the original UAC as recipient. A terminated identity that remains known SHALL return 603.

#### Scenario: Verify early-only after confirmation

- **WHEN** an early-only replacement names a dialog that has since become confirmed
- **THEN** verification SHALL report 486

### Requirement: Leave replacement authorization and sequencing with the application

Verification SHALL expose its eligible dialog or response status without sending or authorizing. The application SHALL authorize and accept the new INVITE before sending BYE on a confirmed original or CANCEL on a locally initiated early original. A policy rejection or failed acceptance SHALL preserve the original.

#### Scenario: Accept before closing the original

- **WHEN** an application authorizes a replacement and successfully accepts its INVITE
- **THEN** the 2xx write SHALL precede BYE or CANCEL on the original

### Requirement: Apply attended transfer URI fields to initial INVITE

A supplied SIP URI with a valid Replaces URI field SHALL provide the decoded Replaces field and its optional Require field when preparing an independent initial INVITE or a dialog initial INVITE with that default target. The URI method selector, when present, SHALL be INVITE. The prepared Request-URI SHALL exclude the query and method selector.

#### Scenario: Prepare a replacement from an approved SIP URI

- **WHEN** either preparation path receives percent-encoded Replaces and Require URI fields
- **THEN** it SHALL place their values in message headers and use the SIP URI without its query as Request-URI

### Requirement: Guard transmission of URI-derived replacement INVITE

The sender SHALL validate a URI-derived replacement request after application transmit edits and before wire admission. Every required extension SHALL be supported locally and preserved on the wire. The same guard SHALL apply to a native redirect or interval retry of the request. Ineligible submissions SHALL produce no wire request.

#### Scenario: Reject an unsupported option added to the draft

- **WHEN** a resulting replacement INVITE requires a locally unsupported extension
- **THEN** it SHALL fail submission before writing the request
