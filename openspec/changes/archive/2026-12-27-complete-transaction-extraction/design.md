# Design

Move INVITE client response classification and server admission gates, server response wire validation, and server CANCEL reservation and claim state into `transaction`. Keep endpoint registration, effect order, dialog association, logger, transport and timer ownership at the assembly boundary.

Use the dependency direction and ownership rules in ADR 0005. Preserve the existing admission and publication points, and run the moved and affected tests.
