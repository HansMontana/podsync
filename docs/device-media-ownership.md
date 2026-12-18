# Device media ownership and interrupted sync recovery

`Podsync/managed-files.txt` is the authoritative path-based ownership record.
Only paths in that committed manifest may be reused, replaced, retained, or
deleted as Podsync media. `pending-managed-files.txt` is retained only for
backward-compatible cleanup; its entries do not grant ownership. Existing
pending-only media from older interrupted syncs remains unmanaged unless the
same path is independently present in the committed manifest.

New media is copied to a temporary file in its destination directory, synced,
closed, and atomically published using the OS no-replace rename interface. The
destination never becomes visible as a partial copy, and a collision is refused
without overwriting or removing the existing file. If the mounted filesystem
does not support the OS no-replace operation, Podsync stops with an error; it
does not fall back to overwriting rename or final-path streaming.

Successfully published media paths are checkpointed in groups of at most 16.
The group size is internal and may change with measured portable-storage
performance. Previously committed paths remain in each checkpoint. The final
manifest still reconciles obsolete paths only after media and playlist
application succeeds. Handled episode-local acquisition failures retain their
existing behavior and do not claim failed paths.

## Recovery boundaries

- A copy failure before publication leaves the old destination untouched. The
  temporary file is cleaned up by normal error handling.
- Successful publications in earlier groups are committed before the next
  group. A handled failure in the active group checkpoints any copies already
  confirmed published in that group before returning.
- Abrupt termination can leave up to 16 complete files published but not yet
  checkpointed. On restart, path existence, size, content, and pending intent
  cannot prove who created them. Podsync refuses an existing path absent from
  committed ownership and asks the user to inspect and move the ambiguous file
  before retrying.
- If a manifest or signature write reports an error, its durable outcome may
  be uncertain. The next invocation reloads device state. A visible,
  uncommitted destination remains unmanaged and is refused.
- If a group signature checkpoint fails after the manifest checkpoint, Podsync
  continues to finalization and makes a final signature-save attempt. If that
  final save succeeds, the invocation still reports the earlier checkpoint
  error even though final state was recorded; an unattended retry then runs
  normally without reacquiring those signed files.
- Before replacing committed media, Podsync stores the reserved nonmatching
  signature `!pending-replacement`. If interrupted after that marker, the next
  invocation treats the media as needing acquisition. Successful completion
  replaces the marker with the normal delivery signature. This may cause a
  redundant reacquisition if the interruption happened before the replacement,
  but it avoids trusting a stale delivery signature.
- Newly published paths are checkpointed before final signature persistence.
  If termination occurs in that interval, the complete committed file may be
  reused under existing unsigned-media rules; its signature is written on a
  successful subsequent sync. The signature is delivery metadata, not proof of
  file provenance.

The device lock serializes cooperating Podsync operations that use the same
mounted device and locking semantics. The manifest is path-based authority: it
does not detect arbitrary external replacement or mutation of a file at an
already committed path. The no-replace operation protects an unowned destination
at publication time; it is not a comprehensive defense against arbitrary
concurrent filesystem modification.

## Downgrade compatibility

The manifest and signature JSON formats are unchanged. The reserved signature
value is a nonempty string, so the existing signature reader accepts it and the
inspected earlier comparison code treats it as a mismatch, not a valid
signature. It is intentionally not a hash of file content.

Do not run an older Podsync binary against a device while
`pending-managed-files.txt` contains entries or a signature contains
`!pending-replacement`. Older sync code may treat pending-only paths as owned,
or may have different recovery behavior. Use the corrected version to finish a
sync or conservatively resolve ambiguous files before downgrading. A successful
sync clears the legacy pending manifest and replaces active markers with normal
signatures.

For filesystem-specific atomic publication validation, use the
[disposable FAT-family validation procedure](development-devicefs-validation.md).
