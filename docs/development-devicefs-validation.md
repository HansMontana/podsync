# Device filesystem validation

New media is published with atomic no-replace rename: Linux uses
`renameat2(RENAME_NOREPLACE)` and macOS uses `renameatx_np(RENAME_EXCL)`. The
mounted filesystem must support the operation; Podsync does not fall back to
overwriting an existing destination. The publication test also creates and
reopens 255-byte UTF-8 media and playlist components, then verifies that a
no-replace attempt cannot overwrite the long Unicode media file. Case-alias
checks remain part of the same mounted-filesystem test.

To test a **verified, disposable, already-mounted** filesystem:

```bash
scripts/test-devicefs-mounted-fs.sh /absolute/path/to/mount FAT32
scripts/test-devicefs-mounted-fs.sh /absolute/path/to/mount exFAT
```

The harness does not mount, format, or detach storage. Verify the mounted
filesystem type before running it, and never point it at a player or personal
data. Native host-filesystem tests do not establish FAT-family support. See the
[PR #20 validation record](https://github.com/HansMontana/podsync/pull/20#issuecomment-7851815704)
for the tested revisions and platform results.
