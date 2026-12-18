# Device filesystem publication validation

Podsync publishes newly acquired media by writing a complete temporary file in
the destination directory and invoking the platform's atomic no-replace rename:

- Linux: `renameat2(..., RENAME_NOREPLACE)`.
- macOS: `renameatx_np(..., RENAME_EXCL)`.

If the filesystem or OS does not support the requested flag, publication must
fail with an actionable error. There is no overwrite or visible-partial-file
fallback. These operations are filesystem-dependent; native ext4/APFS tests do
not establish FAT-family support.

## Reusable mounted-filesystem check

The opt-in integration test operates only below a caller-provided root and
removes the test directory when it exits. It verifies:

- exclusive file creation and collision preservation;
- complete-file publication with the platform no-replace operation;
- no-replace collision preservation, including that the staged source remains;
- case-insensitive name collision refusal through both atomic publication and
  the ordinary file-plan path;
- directory synchronization behavior;
- legacy pending-only media refusing reuse after a simulated interruption;
- committed manifest and signature writes on the mounted filesystem.

It does not mount, format, or detach anything. The label is recorded in test
output but cannot prove the filesystem type; verify the mount with the host's
filesystem tools before invoking the test:

```bash
scripts/test-devicefs-mounted-fs.sh /absolute/path/to/mount FAT32
scripts/test-devicefs-mounted-fs.sh /absolute/path/to/mount exFAT
```

Run the same test with the release architecture's Go toolchain on each host.
Keep the output together with OS/kernel version, filesystem type, mount
options, and test-binary revision. Directory `Sync` may report unsupported on a
filesystem; the test records that fact, matching Podsync's tolerated
`EINVAL`/`ENOTSUP` directory-sync behavior. File `Sync` and publication errors
must be reported as failures.

Measure the initial-sync persistence trade-off on each relevant storage class
with:

```bash
go test ./internal/adapters/devicefs -run '^$' \
  -bench '^BenchmarkOwnershipCheckpoint1200$' -benchtime=1x -count=1
```

The benchmark compares per-file state writes with groups of 8, 16, and 32. Each
group persists confirmed ownership and the corresponding delivery signatures.
It reports elapsed time, logical manifest/signature bytes rewritten, state-file
writes, and file/directory sync attempts. It uses the host's temporary
filesystem, so repeat the benchmark with the benchmark temp directory on the
disposable FAT mount before using results to characterize FAT performance:

```bash
TMPDIR=/absolute/path/to/disposable/mount go test ./internal/adapters/devicefs \
  -run '^$' -bench '^BenchmarkOwnershipCheckpoint1200$' -benchtime=1x -count=1
```

This estimates an initial sync with no prior replacement markers and excludes
generated playlist contents; writing the final manifest with playlist entries
can add one more manifest replacement.

## Linux disposable FAT32 and exFAT images

These commands create new image files under a temporary directory. Mount and
unmount require filesystem privileges on most Linux installations. Obtain
explicit authorization before running the privileged mount commands. Never
substitute a block device or a player mount for the image path.

```bash
tmp="$(mktemp -d)"
truncate -s 512M "$tmp/fat32.img"
mkfs.vfat -F 32 -n PODSYNC32 "$tmp/fat32.img"
mkdir "$tmp/fat32-mnt"

# Privileged mount: only after authorization; target is the disposable image.
sudo mount -t vfat -o loop,uid="$(id -u)",gid="$(id -g)" "$tmp/fat32.img" "$tmp/fat32-mnt"
findmnt --target "$tmp/fat32-mnt" -o TARGET,SOURCE,FSTYPE,OPTIONS
scripts/test-devicefs-mounted-fs.sh "$tmp/fat32-mnt" FAT32
sudo umount "$tmp/fat32-mnt"

truncate -s 512M "$tmp/exfat.img"
mkfs.exfat -n PODSYNC_TEST "$tmp/exfat.img"
mkdir "$tmp/exfat-mnt"

# Privileged mount: only after authorization; target is the disposable image.
sudo mount -t exfat -o loop,uid="$(id -u)",gid="$(id -g)" "$tmp/exfat.img" "$tmp/exfat-mnt"
findmnt --target "$tmp/exfat-mnt" -o TARGET,SOURCE,FSTYPE,OPTIONS
scripts/test-devicefs-mounted-fs.sh "$tmp/exfat-mnt" exFAT
sudo umount "$tmp/exfat-mnt"

rm -rf "$tmp"
```

If the filesystem utilities, mount driver, or no-replace operation are
unavailable, record the exact error and do not infer support from a different
filesystem. Do not remove the temporary directory until both mounts have been
unmounted.

## macOS FAT32 image validation on the M1 Mac

Run from the repository checkout on the M1 Mac with Go installed. These commands
create and attach only a new sparse disk image. They do not use `sudo`; if
macOS requests elevated authorization, stop and obtain explicit approval before
continuing.

```bash
tmp="$(mktemp -d)"
mkdir "$tmp/fat32-mnt"
hdiutil create -size 1g -fs FAT32 -volname PODSYNC32 \
  -layout MBR -format UDRW -o "$tmp/podsync-fat32.dmg"
hdiutil attach -nobrowse -mountpoint "$tmp/fat32-mnt" "$tmp/podsync-fat32.dmg"

# Confirm diskutil reports FAT32/MS-DOS FAT32, and note the macOS version.
sw_vers
diskutil info "$tmp/fat32-mnt"
scripts/test-devicefs-mounted-fs.sh "$tmp/fat32-mnt" FAT32

hdiutil detach "$tmp/fat32-mnt"
rm -rf "$tmp"
```

Do not run the test unless `diskutil info` confirms that the mount is FAT32.
If `hdiutil create` or attach chooses/reports another filesystem, stop and
record the result rather than treating it as FAT32 evidence.

For separate exFAT evidence, repeat with `-fs ExFAT`, an `exfat-mnt` mount
directory and label `exFAT`; verify the resulting filesystem in `diskutil info`
before testing. Report FAT32 and exFAT results separately.

## Failure and interruption checks

The normal Go regression suite uses synthetic roots and deterministic injected
failures to cover ENOSPC, publication substitution, ownership-write failure,
signature invalidation, and restart/reconciliation. The mounted-image test also
launches a child process that publishes media and exits without recording
ownership; the parent reloads state and tests reconciliation against that same
path. It adds filesystem-specific syscall and persistence evidence. Confirm:

- a file published without a committed manifest entry is refused as an
  unmanaged collision;
- a manifest-committed file can be reused;
- pending intent never changes those outcomes;
- a replacement with the reserved signature marker is reacquired;
- unrelated destination bytes are unchanged.

This procedure does not simulate power loss, USB disconnect behavior, or
arbitrary external writers. The committed manifest remains path-based
authority. If a file is published but ownership persistence does not complete,
Podsync cannot prove provenance after restart and conservatively asks the user
to inspect and move the ambiguous file before retrying.
