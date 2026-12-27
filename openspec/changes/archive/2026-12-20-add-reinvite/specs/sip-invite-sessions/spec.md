## ADDED Requirements

### Requirement: Established re-INVITE and full SDP

Either role SHALL be able to prepare and submit an offered or offerless re-INVITE on its established dialog. Preparation SHALL send nothing and leave the session Confirmed. Successful acknowledgement SHALL keep the session Confirmed and expose the updated active descriptions. Supported full SDP SHALL interoperate with Pion SDP v3.0.20 in both initial and modification directions, including applicable provisional, final, ACK and mixed entities.

#### Scenario: Exchange and preserve full modified descriptions

- **WHEN** endpoints send offered and offerless requests with full SDP and the peer answers in the applicable response or ACK
- **THEN** the selected SDP SHALL preserve origin, timing, media, formats and direction, including a changed version and media port
- **AND** the same established dialog and session SHALL remain Confirmed

### Requirement: Application control of incoming re-INVITE

An offered incoming re-INVITE SHALL notify the application of its offer before response control. The application SHALL be able to send provisional and final responses or delegate an automatic success after an answer is available. An offerless incoming re-INVITE SHALL use the configured local-offer control or active local description without an incoming-offer notification.

#### Scenario: Application selects automatic or manual response

- **WHEN** an incoming modification delivers a remote offer and the application selects manual or automatic handling
- **THEN** the endpoint SHALL either accept application responses or send the success using its staged answer

#### Scenario: Solicit the active local offer

- **WHEN** an offerless incoming modification has no local-offer control and an active local description exists
- **THEN** the response SHALL offer that description for answering in ACK

### Requirement: Retain active parameters after an ordinary failure

An ordinary failed modification SHALL keep the previous active descriptions and Confirmed state. A completed Contact target refresh SHALL follow its dialog contract independently.

#### Scenario: Reject changed media

- **WHEN** a pending media change receives 488 and its failure is acknowledged
- **THEN** a later offerless re-INVITE SHALL still solicit the previous active description

### Requirement: Re-INVITE overlap and collision responses

The endpoint SHALL prevent a second local INVITE while an INVITE exchange is pending in either direction, including while an inbound final response awaits its ACK or deadline. A crossing incoming INVITE during an outgoing one SHALL receive 491. A higher-CSeq incoming INVITE before an earlier incoming final SHALL receive 500 with Retry-After from 0 to 10 seconds inclusive.

#### Scenario: Prevent overlapping media changes

- **WHEN** a second outgoing or incoming re-INVITE conflicts with a pending exchange
- **THEN** the second request SHALL be refused according to its direction and the first SHALL remain answerable

#### Scenario: An ACK for a pending offer or answer has not arrived

- **WHEN** an inbound modification crosses the initial success ACK or the ACK carrying a delayed answer
- **THEN** the endpoint SHALL respond with 491 while the dialog remains live
- **AND** an exact success ACK SHALL lift the local overlap gate without shortening Timer L

### Requirement: Single retry after collision

When the application elects a retry after 491, the session SHALL schedule at most one attempt. The delay SHALL be randomly selected in 10 ms units between 2.1 and 4 seconds for a Call-ID creator or 0 and 2 seconds otherwise.

#### Scenario: Retry a still-wanted modification

- **WHEN** an outgoing re-INVITE receives 491 and retry was selected
- **THEN** one replacement request SHALL be sent inside the delay range if the session can still modify

### Requirement: Cancel modification without ending the session

An application SHALL be able to cancel a pending outgoing re-INVITE separately from ending the session. Before provisional progress it SHALL defer CANCEL with no prepared request. On provisional progress it SHALL send the deferred CANCEL or allow explicit preparation and submission after progress.

#### Scenario: Cancel an outgoing re-INVITE

- **WHEN** the application requests cancellation before or after a provisional response
- **THEN** the session SHALL defer or prepare the matching CANCEL according to the current INVITE progress

### Requirement: Inbound modification cancellation

A matching CANCEL SHALL receive 200. If the proposed change has not taken effect, a pending re-INVITE SHALL receive 487 and the old session parameters SHALL survive. If a change has already executed, the server SHOULD complete a still-pending exchange with success. An already sent success SHALL survive cancellation and SHALL be acknowledged.

#### Scenario: Cancel before or after execution

- **WHEN** the server receives a matching CANCEL before application execution or after the executed claim
- **THEN** the request SHALL receive 200 and the modification SHALL settle with 487 or success respectively
- **AND** the established session SHALL not be ended by cancellation

### Requirement: Modification success acknowledgement timeout

A 2xx to re-INVITE SHALL repeat on the original schedule until matching ACK or original 64 × T1. At unacknowledged expiry the server SHOULD end the original dialog by BYE, subject to a newer re-INVITE after target refresh as specified by RFC 6141.

#### Scenario: No ACK for a modification final

- **WHEN** the original 64 × T1 elapses after modification success without the matching ACK
- **THEN** replay SHALL stop and the server SHOULD send BYE to terminate that dialog

### Requirement: End on outgoing modification dialog loss

A received 481 or 408, or local outgoing re-INVITE timeout, SHALL trigger BYE and Disconnected with the corresponding cause. Transaction ACK to a received unsuccessful final SHALL precede BYE. Silence SHALL use a local 408.

#### Scenario: Explicit failure or silence

- **WHEN** an outgoing modification receives a dialog-loss status or times out
- **THEN** BYE SHALL follow the applicable failure acknowledgement and the session SHALL retain the original cause

#### Scenario: An admitted modification crosses session termination

- **WHEN** BYE ends participation while an admitted re-INVITE still awaits its final
- **THEN** the receiver SHALL complete any pending inbound transaction with its applicable final
- **AND** the UAC SHALL acknowledge a valid late 2xx without committing media again
- **AND** an ended outgoing modification waiting in Proceeding SHALL release its holds at a bounded deadline
