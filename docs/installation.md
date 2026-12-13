# Installation and upgrades

## Install or upgrade

The standalone `install-podsync.sh` asset is published with the first release
that contains this feature. Download the script and run it with Bash:

```bash
curl -fLO https://github.com/HansMontana/podsync/releases/latest/download/install-podsync.sh
bash install-podsync.sh
```

Run the same command later to upgrade. The installer places the executable at
`~/.local/bin/podsync`, creates `~/.local/bin` when needed, and uses the latest
stable GitHub release. It does not need root privileges, a connected iPod, or
interactive input. It never edits shell startup files. If the install directory
is not on `PATH`, it prints a current-session command and instructions for the
detected Bash, Zsh, or other shell.

If you want to check the downloaded installer before running it, also download
the release checksum file and compare the `install-podsync.sh` entry:

```bash
curl -fLO https://github.com/HansMontana/podsync/releases/latest/download/checksums.txt
expected="$(awk '$2 == "install-podsync.sh" { print $1 }' checksums.txt)"
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum install-podsync.sh | awk '{ print $1 }')"
else
  actual="$(shasum -a 256 install-podsync.sh | awk '{ print $1 }')"
fi
if [ -z "$expected" ] || [ "$actual" != "$expected" ]; then
  printf 'Installer checksum verification failed\n' >&2
  exit 1
fi
bash install-podsync.sh
```

## Supported platforms

| System | Release target |
| --- | --- |
| Linux x86-64, including Linux Mint | `linux-amd64` |
| Linux ARM64 / 64-bit Raspberry Pi OS | `linux-arm64` |
| macOS Intel | `darwin-amd64` |
| macOS Apple Silicon, including a Rosetta shell | `darwin-arm64` |

Raspberry Pi 5 requires a 64-bit ARM64 operating system; 32-bit ARM is not a
published target. The fixtures simulate all four targets and Rosetta detection.
That simulation does not establish native Raspberry Pi behavior. macOS CI runs
the fixture suite natively; consult the release smoke checks for the native
architectures tested for a given release.

The script requires Bash 3.2 or newer, `curl`, `tar`, `awk`, `sort`, `cmp`,
`mkfifo`, `install`, `mkdir`, `mktemp`, `mv`, `cp`, `rm`, `chmod`, `sleep`,
`id`, `uname`, and the platform SHA-256 utility (`sha256sum` on Linux or
`shasum` on macOS). `sysctl` is used when available to identify Apple Silicon
from an Intel-reported Rosetta shell. It does not rely on Linux-only locking or
archive utilities. Prebuilt podsync binaries include SQLite and require no Go
toolchain or separate SQLite installation. `ffmpeg` and `ffprobe` are optional
host tools for video-audio extraction.

## Installer behavior and safety

- With no executable, it installs the latest stable version. With an older
  stable executable, it upgrades. It exits without changing the executable
  when already current, refuses downgrades, and refuses development or
  unrecognized versions.
- It rejects symbolic-link installation paths, non-regular or non-executable
  destinations, directories not owned by the user, and directories that are not
  writable. A `mkdir` lock inside `~/.local/bin` serializes concurrent
  installations, including first installs while that directory is being
  created. Existing locks are never removed automatically.
- Downloads use HTTPS, bounded redirects, connection/transfer timeouts, and
  bounded retries. The installer checks the archive against the matching entry
  in `checksums.txt`, requires an exact set of regular archive members, streams
  only the executable from the archive, and checks its stable version before
  installation.
- Version checks run with temporary HOME, XDG config/cache/state/data
  directories, `TMPDIR`, and working directory. Podsync's `--version` startup
  also performs read-only discovery of standard device mount locations and
  opens its invocation log. Under the installer's temporary environment, these
  checks cannot write into the real host configuration, cache, logs, or device;
  device discovery only lists mount directories and checks for a regular
  `Podsync/podsync.db` file.
- The executable is staged in the lock directory, on the destination
  filesystem, then moved atomically into place. A fresh install does not create
  a rollback copy. An upgrade retains one prior executable at
  `~/.local/bin/podsync.previous`; the older backup is not replaced until the
  new executable is verified and installed. Handled signals remove an
  interrupted first install or restore an interrupted upgrade where possible.
- The installer changes only its executable, the one rollback executable, its
  installation directories, and its temporary lock/work files. It does not
  change host or device configuration, diagnostic logs, cached media,
  subscriptions, playback state, device databases, delivery signatures,
  managed-file manifests, or generated playlists. It does not mount devices,
  initialize an iPod, install packages, configure systemd, or start a sync.

The checksum detects corruption relative to the downloaded `checksums.txt`.
Because both are obtained from the same GitHub release, it does not
independently authenticate a compromised release or repository. Review the
source and release before running the installer if that is part of your
security model.

macOS binaries are experimental, unsigned, and not notarized. The installer
does not remove quarantine attributes, disable Gatekeeper, or otherwise weaken
macOS security. A platform execution block during version verification leaves
the current installation untouched.

## Rollback

An upgrade keeps only the immediately preceding executable at
`~/.local/bin/podsync.previous`. After confirming that no installer is running,
restore it atomically:

```bash
bin="$HOME/.local/bin/podsync"
dir="$HOME/.local/bin"
failed="$(mktemp "$dir/.podsync-failed.XXXXXX")"
rollback="$(mktemp "$dir/.podsync-rollback.XXXXXX")"
cp -p "$bin" "$failed"
mv -f "$failed" "$bin.failed"
cp -p "$bin.previous" "$rollback"
mv -f "$rollback" "$bin"
"$bin" --version
```

This restores only the executable. It does not reverse configuration or
persistent-format changes made by later application runs; review release notes
before rolling back a release that changes persistent formats.

## Interrupted operation recovery

If the installer is killed with `SIGKILL` or the computer loses power, its lock
and recovery files remain at:

```text
~/.local/bin/.podsync-updater.lock
```

Do not delete the lock while its recorded process is active. Inspect the PID,
operation mode, phase, and files first:

```bash
lock="$HOME/.local/bin/.podsync-updater.lock"
read -r pid < "$lock/pid"
mode="$(cat "$lock/mode")"
phase="$(cat "$lock/phase")"
printf 'pid=%s mode=%s phase=%s\n' "$pid" "$mode" "$phase"
ps -p "$pid" -o pid=,command=
ls -la "$lock"
```

Verify the PID is not an active installer before proceeding. The `mode` file
distinguishes `install` from `upgrade`:

- **Initial installation:** no rollback candidate is created. If
  `~/.local/bin/podsync` exists, atomic replacement means it is a complete
  executable; inspect it with `--version`. If it is absent, discard an
  incomplete staged operation by removing the stale lock only after confirming
  it is safe, then run the installer again. A staged `podsync.new` is not
  necessary for recovery; re-downloading avoids trusting a file that may have
  been interrupted while staging.
- **Upgrade:** if `podsync.previous.new` exists, it is the staged copy of the
  executable that was installed before replacement. To restore it, stage it
  beside the destination and atomically rename it into place:

  ```bash
  bin="$HOME/.local/bin/podsync"
  dir="$HOME/.local/bin"
  restore="$(mktemp "$dir/.podsync-restore.XXXXXX")"
  cp -p "$lock/podsync.previous.new" "$restore"
  mv -f "$restore" "$bin"
  "$bin" --version
  ```

  If that candidate is absent, inspect `podsync --version` and
  `~/.local/bin/podsync.previous`; do not guess which one to restore.

After recovery is complete, remove the stale lock to permit another run. A
handled signal performs cleanup automatically; `SIGKILL` and power loss cannot
run cleanup. Preserve the lock contents until recovery is complete because it
contains temporary logs, downloaded assets, and recovery candidates.

If the lock has no `mode` file, the process was interrupted during initial lock
setup, before release staging or executable replacement. After confirming the
PID is not active and checking for unexpected files, remove the stale lock and
rerun the installer.

## Manual archive installation

Users who prefer manual installation can download a platform archive and
`checksums.txt` from
[GitHub Releases](https://github.com/HansMontana/podsync/releases/latest),
verify the archive checksum, and extract the four files. The archive contains
`podsync`, `host.template.toml`, `device.template.toml`, and `LICENSE`; the
platform archives remain independent of the standalone installer. See the
[README installation section](../README.md#manual-installation) for a checksum
verification example.
