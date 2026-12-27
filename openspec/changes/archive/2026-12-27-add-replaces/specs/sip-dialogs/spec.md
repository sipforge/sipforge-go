## ADDED Requirements

### Requirement: Match and guard the replacement target

Replaces lookup SHALL match the exact Call-ID and recipient-oriented tags under ASCII case folding. A unique INVITE identity SHALL remain available through an owned guarded handle after successful verification. An absent, ambiguous or non-INVITE identity SHALL report 481. The ordinary dialog registry SHALL retain its exact identity matching rules.

#### Scenario: Match the tags without changing ordinary dispatch

- **WHEN** Replaces supplies equivalent tags with different ASCII spelling
- **THEN** the checker SHALL acquire the matching dialog while normal dialog dispatch retains its exact key rules
