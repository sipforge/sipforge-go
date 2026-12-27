## Decisions

Dialog keys and snapshots live in `dialog` and use the public transaction
role. Snapshot cloning preserves header ownership and the wire order of
routes. Inbound key calculation uses To as local and From as remote,
preserving exact spelling and existing compact and repeated header rules.

Record-Route projection owns copies of both the original rows and the
equivalent Route rows. Server order follows the original rows and client
order reverses them. Existing SIP URI and Contact admission remains in force.

The endpoint still owns atomic branch attachment, resource limits and
callback dispatch. This step depends on transaction wire policy without
requiring the transaction event implementation to move.

## Verification

Run the public package identity, clone and route tests and the endpoint
INVITE, dialog, event, transfer and recording cases. Run ordinary and race
tests and strict OpenSpec validation. Separate review was waived.
