# Device media ownership and recovery

Only paths in the committed `Podsync/managed-files.txt` are owned media.
Pending intent—including entries in a legacy `pending-managed-files.txt`—does
not authorize reuse, replacement, retention, or deletion.

New media is published atomically without replacing an existing destination.
For each group of up to 16 published files, Podsync saves delivery signatures
before adding new paths to the committed manifest. A checkpoint failure stops
the sync. After an abrupt interruption, complete files not yet recorded in the
manifest are ambiguous: Podsync refuses them and asks you to inspect and move
them before retrying. Path existence, size, and content do not establish
ownership.

Before replacing owned media, Podsync records `!pending-replacement` so an
interrupted replacement is reacquired rather than trusted with a stale
signature. Signatures describe delivery metadata; they do not prove file
provenance.

Do not downgrade to an older Podsync version while pending manifest entries or
`!pending-replacement` markers remain. Older versions may treat pending-only
paths as owned. The manifest is path-based and cannot detect arbitrary external
changes to files already at committed paths.
