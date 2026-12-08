# podsync User Guide

`podsync` synchronizes configured podcasts to a Rockbox iPod. The iPod is the
authoritative state location: the SQLite database and TOML configuration live
under `Podsync/` on the device.

## Safety Model

Podsync can detect a single mounted device in standard user mount locations.
Pass the mounted device root explicitly when more than one device is present
or when the mount is non-standard:

```bash
podsync status -device-root /media/hansmontana/HANSPOD
```

Set `PODSYNC_DEVICE_ROOT` to use a non-standard mount without repeating the
flag.

Podsync does not mount or eject devices. Mount the iPod before running a
command; one-shot commands can initialize a new device.

Run a read-only device integrity check with:

```bash
podsync verify
```

This validates every manifest-managed file as an existing, non-empty regular
file without changing the device.

Before the first real sync:

1. Mount the iPod normally.
2. Check the mount path and device contents.
3. Run `sync --dry-run`.
4. Review the selected episodes, Trash additions and retained entries, and the
   managed files listed for deletion.
5. Run `sync` only after the plan is acceptable.

Sync reuses existing media with filesystem checks by default. Pass
`-verify-media` to inspect selected existing MP3 tags and repair missing
metadata. Large transfers are processed in batches targeting 5 GiB or 200
episodes, whichever comes first.

Only manifest-listed podsync paths are eligible for deletion. Podsync does not
delete `AUDIO/`, `iPod_Control/`, or other files created outside podsync. Sync
can write or replace its selected generated `Podcasts/<logical-feed>/...` and
`Playlists/...` destinations even when they were not in an earlier manifest.
Existing generated audio is reused when it is a non-empty regular file. A
stored delivery signature must match when present; unsigned MP3s do not rely on
the publisher's reported enclosure length, while other unsigned media must
match the expected length. Existing MP3 metadata is inspected only when
`-verify-media` is supplied. Preparation progress is reported against the full
selected episode set, even when the transfer is split into batches.
Individual downloads are limited to 5 GiB by default and RSS responses to 32 MiB.
See [Host Configuration](#host-configuration) for configuring the limit.

## Build

Requirements:

- Go 1.26.0 or later

Build the command:

```bash
go build -o podsync ./cmd/podsync
```

Show the version of a local build:

```bash
./podsync version
./podsync --version
```

Published releases use semantic-version tags such as `v0.1.0`. Release
archives are provided for Linux amd64, Linux arm64, macOS Intel, and macOS
Apple Silicon. Each archive contains the `podsync` executable and the project
license. The macOS artifacts are experimental CLI builds. They are unsigned and
not notarized, so macOS may show a Gatekeeper
warning after download.

Download the archive for your platform and `checksums.txt` from the same
release. Verify it before extracting or running it. Replace the version and
architecture with the release you downloaded:

```bash
version=0.1.2
target=linux-amd64 # linux-arm64, darwin-amd64, or darwin-arm64
artifact="podsync_${version}_${target}.tar.gz"
expected="$(awk -v name="$artifact" '$2 == name {print $1}' checksums.txt)"
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$artifact" | awk '{print $1}')"
else
  actual="$(shasum -a 256 "$artifact" | awk '{print $1}')"
fi
test -n "$expected" && test "$actual" = "$expected"
tar -xzf "$artifact"
./podsync --version
```

Checksums help detect corruption but do not independently authenticate a
compromised release source. After verifying a macOS archive, use macOS's normal
approval flow if Gatekeeper requires confirmation. Do not bypass the warning
before verifying the archive.

Run the test suite:

```bash
go test -count=1 ./...
```

## Host Configuration

Host settings are optional and belong to the computer, not the iPod. Podsync
does not create the file automatically. Its location follows Go's
`os.UserConfigDir` convention:

- Linux: `$XDG_CONFIG_HOME/podsync/config.toml`, or `~/.config/podsync/config.toml`
  when `XDG_CONFIG_HOME` is unset.
- macOS: `~/Library/Application Support/podsync/config.toml`.

Example:

```toml
[device]
root = "/media/ipod"

[staging]
directory = "/mnt/large-disk/podsync-staging"

[downloads]
max_size_mib = 5120
```

Each setting can be overridden on a run. Precedence is command-line flag, then
environment variable, then this file, then the default:

| Setting | Command-line flag | Environment variable | Host TOML key | Default |
| --- | --- | --- | --- | --- |
| Device root | `-device-root PATH` | `PODSYNC_DEVICE_ROOT` | `device.root` | Detect one mounted device in a standard location |
| Staging parent | `-staging PATH` | `PODSYNC_STAGING` | `staging.directory` | System temporary directory |
| Download limit | `-max-download-mib N` | `PODSYNC_MAX_DOWNLOAD_MIB` | `downloads.max_size_mib` | 5120 MiB (5 GiB) |

Configured host paths must be absolute. Command-line and environment path values
retain their normal filesystem path behavior. The staging path is a parent for a
temporary per-run directory and must be outside the device root. If no staging
location is configured, podsync uses the system temporary directory (including
`TMPDIR` on Linux).

The download limit applies to episode downloads. The settings file is specific
to this computer; it does not hold podcast or playback state.

## Video-audio fallback

`-extract-video-audio` is an opt-in fallback for RSS items that declare an
**audio enclosure** but whose enclosure URL responds with video. It is not a
feature for subscribing to video feeds; RSS items declared only as video remain
excluded.

Enable it for one sync or update:

```bash
podsync sync -extract-video-audio
podsync update -extract-video-audio
```

The host must have `ffprobe` and `ffmpeg` available on `PATH`; the FFmpeg build
also needs an MP3 encoder for fallback conversion. Podsync downloads the video
to host staging, probes its first audio stream, and writes audio only to the
iPod. It stream-copies audio formats known to play on the targeted Rockbox iPod
mini 2G when a suitable container is available (including AAC/ALAC in M4A,
MP3, FLAC, Vorbis, Opus, AC3, WavPack, TTA, WMA, ADX, Speex, MPEG audio, and
common PCM WAV). Other decodable codecs are encoded to MP3. If there is no audio
stream, the required tools are missing, or extraction and fallback conversion
fail, podsync warns and skips that episode. Ordinary download errors follow the
usual sync error and existing-file retention behavior.

The video download is subject to the configured per-episode limit (5 GiB by
default) and a bounded two-hour media-request timeout. The host needs temporary
free space for the video and extracted audio; staging stays outside the iPod.
Podsync stores the actual output path and source signature with device-managed
state on the iPod. On a later run, a matching extracted file is reused without
`-extract-video-audio` or FFmpeg.

The flag affects only whether podsync may extract a newly selected video
response. It does not change feed selection or backfill older episodes if an
episode is skipped. If replacement is skipped but an older managed audio file
exists, that playable file is retained in the playlist with its original source
signature until replacement succeeds or the episode is no longer selected.

The `-config PATH` option is separate: it supplies feed, briefing, and device
integration settings that belong in `Podsync/podsync.toml` on the iPod. It is
not the host settings file.

## Device Configuration

Validate a device configuration file before using it:

```bash
podsync validate-config -config ./configs/briefing.toml
```

Normal device commands copy an explicitly supplied config to:

```text
Podsync/podsync.toml
```

If `-config` is omitted, commands read that device-local file.

To initialize a device, first run `reconcile -device-root ... -config ...`.
After that, config-less device commands use `Podsync/podsync.toml`.

Example source and logical-feed configuration:

```toml
[[source]]
id = "news"
url = "https://example.com/news.xml"

[[feed]]
id = "world"
title = "World News"
source = "news"
order = "newest_first"
limit = 5
unplayed_only = true

[feed.filter]
title_contains = "World"
```

Logical-feed selection is a rolling queue. Played episodes are filtered first,
then older unplayed episodes fill the configured limit.

Feed and enclosure URLs must use HTTPS. Podsync rejects remote hosts that
resolve to loopback, private, link-local, unspecified, or multicast addresses.
Podsync does not use environment-configured HTTP proxies for these requests.

`limit = 0` or an omitted limit means no limit. Valid ordering values are
`newest_first` and `oldest_first`.

`feed.order`, `briefing.section.order`, and `briefing.section.limit` are
required. A briefing section uses its referenced logical feed's source and
filter, but uses its own ordering, limit, and `unplayed_only` setting.

## Trash Playlist

An optional `[trash]` section keeps a bounded, device-local buffer of managed
episode audio that is no longer selected by any logical-feed playlist or
briefing:

```toml
[trash]
title = "Recently Removed"
limit = 100
```

The title determines the generated playlist filename (after the same safe-name
sanitization used for other playlists). If omitted or blank, the filename is
`Trash.m3u8`. The limit must be positive and counts unique episodes across all
feeds.

Trash includes only audio already managed on the iPod; it does not download
extra episodes. An episode skipped in one briefing stays active if another feed
or briefing still selects it. Otherwise, when sync would remove its audio, it
enters Trash rather than being deleted immediately. The playlist is ordered by
when each episode entered Trash, newest first. That admission time is retained
across computers and syncs; publication date and then a stable identity/path
break ties when entries are admitted together.

When Trash exceeds its limit, entries that fall outside the retained set become
eligible for deletion. Enabling Trash for the first time can therefore delete
managed files beyond the configured limit. Use `sync --dry-run` first; it lists
the paths being added, retained, and deleted. Files still present after their
RSS metadata disappears use their managed filename as a playlist display
fallback and are not assigned a domain episode identity from that filename.

Changing `title` renames the playlist without resetting admission times. If the
section is removed, podsync preserves the last Trash playlist and its retained
audio instead of clearing them. Restore `[trash]` to resume managing the list.

## Briefings

Briefings contain ordered sections:

```toml
[[briefing]]
id = "morning"
title = "Morning Briefing"

[[briefing.section]]
feed = "world"
order = "newest_first"
limit = 1
unplayed_only = true
```

Briefing sections behave differently from rolling logical-feed playlists. A
section uses the referenced logical feed's source and filter, then applies its
own ordering and episode limit first. When `unplayed_only = true`, a completed
or skipped episode in that selected window suppresses the section; older
episodes are not substituted.

## Commands

Show all commands:

```bash
podsync --help
podsync help
```

Show command-specific help:

```bash
podsync sync --help
podsync help sync
```

Reconcile configured source feeds into the device database:

```bash
podsync reconcile \
  -device-root /media/hansmontana/HANSPOD \
  -config ./configs/briefing.toml
```

Refresh all configured source feeds:

```bash
podsync refresh -device-root /media/hansmontana/HANSPOD
```

`refresh` fetches up to four sources concurrently and persists successful source
results as one batch. Failed sources retain their previous state. Cancellation
does not persist the in-progress batch. `sync` uses stored episodes and does not fetch RSS; use
`reconcile` or `feed add`, then configure a logical `[[feed]]` entry, then
`refresh` and `sync` for new feed content.

Run the normal production workflow, which refreshes feeds, syncs selected media,
and verifies all managed files:

```bash
podsync update
```

Deep existing-MP3 metadata verification is optional:

```bash
podsync update -verify-media
```

The update workflow stops when refresh has no successful sources or sync fails.
When some sources refresh successfully and others fail, it syncs the available
data, runs final verification, and returns a non-zero status describing the
refresh failures.

Show state and playback counts:

```bash
podsync status -device-root /media/hansmontana/HANSPOD
```

List source feeds without requiring a config file:

```bash
podsync feed list -device-root /media/hansmontana/HANSPOD
```

The output columns are durable numeric feed ID, RSS feed name, and URL. Use the
source ID from configuration, rather than the listed numeric ID or RSS name,
with `feed remove -id`.

Add or remove a source feed. `feed add` creates only the RSS source; add a
logical `[[feed]]` configuration entry before `sync` can select its episodes:

```bash
podsync feed add \
  -device-root /media/hansmontana/HANSPOD \
  -id technology \
  -url https://example.com/technology.xml

podsync feed remove \
  -device-root /media/hansmontana/HANSPOD \
  -id technology
```

Removal is rejected while a logical feed still references the source. It deletes
the matching source feed and its episodes from the device database immediately.
Previously managed media remains until a later sync removes it.

Generate one logical-feed playlist:

```bash
podsync playlist \
  -device-root /media/hansmontana/HANSPOD \
  -id world
```

Generate one briefing playlist:

```bash
podsync briefing \
  -device-root /media/hansmontana/HANSPOD \
  -id morning
```

Preview desired managed paths without downloading or changing device files:

```bash
podsync sync \
  -device-root /media/hansmontana/HANSPOD \
  -dry-run
```

Apply a sync:

```bash
podsync sync -device-root /media/hansmontana/HANSPOD
```

Downloads first go to host-side staging. An explicit `-staging` path must be
outside the device root. Device files are written through temporary files and
renames. Managed deletions happen only after downloads and playlist writes
succeed. After file application succeeds, supplied configuration is recorded as
a pending device-local transaction while SQLite state and the final
configuration are persisted. If either persistence step is interrupted, the
next mutating command completes the pending transaction.

Normal syncs reuse selected existing MP3s without inspecting their metadata.
Pass `-verify-media` to inspect and repair missing tags; this is slower on large
archives. Newly downloaded MP3 files are always normalized.

## Logging

CLI logs are written to stderr in a concise timestamped format:

```text
2026-08-17T12:51:28.508+02:00	INFO	sync	Starting sync
2026-08-17T12:51:31.102+02:00	WARN	sync	Keeping an unreadable existing file
```

Help text remains plain command output. Runtime logs report command lifecycle,
sync milestones, recoverable warnings, failures, and final summaries without
printing every individual file by default.

## Playback State

Podsync reads Rockbox playback information without writing Rockbox databases.
Sources are used in this order:

1. TagCache records are preferred when a path exists there.
2. A valid positive `.rockbox/playback.log` record supersedes a zero-count
   TagCache record; otherwise the log fills paths missing from TagCache.
3. Missing or untrusted records are treated as unplayed.

A playback-log entry counts as played only when at least 90% of the episode
duration was reached. A valid shorter entry is recorded as skipped. These are
threshold-based classifications from elapsed time, not an explicit Rockbox
signal of the listener's intent. A partial log alone does not count as played
for a regular feed's `unplayed_only`, but it is consumed by briefing sections
using `unplayed_only = true`.

TagCache play count is imported separately and any positive count currently
counts as played by podsync. In the inspected Rockbox implementation, runtime
data gathering can increment that count after a partial session (normally once
at least 15 seconds elapsed); it does not guarantee that the episode was
completed. When a matching TagCache path has a zero count, a positive playback
log can supply playback evidence. Missing or untrusted records remain unplayed.

Rockbox playback logging can be enabled from its playback/settings menu. The
log is useful for newly played files before TagCache is refreshed.

Without the optional marker integration below, update Rockbox’s own database
after syncing new audio, usually through:

```text
Settings -> General Settings -> Database -> Update Now
```

This is not required merely to play a generated path-based playlist, but it is
needed for Rockbox database browsing and for TagCache statistics on newly added
files.

The following is an **experimental, fork-only** integration for the personal
[`HansMontana/rockbox`](https://github.com/HansMontana/rockbox) fork. It is not
an upstream Rockbox feature and requires a fork build containing the marker
support documented in that repository. Add this to `Podsync/podsync.toml`:

```toml
[integrations.rockbox]
tagcache_update_marker = true
```

When enabled, `sync` and `update` create
`.rockbox/tagcache_update.pending` after podcast media is added, replaced,
deleted, or rewritten. In this fork, Rockbox checks for the marker at startup
and when a TagCache scan starts. After running the deleted-file reference
check, Rockbox attempts to remove the marker if the TagCache build reported
success and the commit was not delayed. Marker removal is not an acknowledgment
that the separate reference check succeeded; podsync does not receive that
result. A failed or delayed build leaves the marker for a later firmware retry.
Podsync never writes TagCache databases directly. This setting is disabled by
default, is not autodetected from the device, and has no effect on upstream or
other Rockbox builds.

If the marker cannot be created, podsync leaves the request pending, completes
the normal sync, and retries it on a later run.

During sync, podsync fills missing metadata on MP3 files using the RSS episode
and feed state. It fills the title, album, artist, `Podcast` genre, and
publication year when available without replacing existing values. Existing
selected MP3 files are inspected only when `-verify-media` is supplied. Other
audio formats are copied without metadata changes.

## Storage and Deletion

The SQLite database stores feed and episode metadata, not audio files or
playback logs. A normal feed refresh replaces that feed's current episode set;
an `archive = true` logical feed retains known historical episodes even when
the RSS source exposes only a recent window.

Host staging files are removed after a normal or failed sync. A forcibly killed
process can leave a temporary staging directory under `/tmp`; it is safe to
remove stale `podsync-staging-*` directories after confirming no sync is
running.

On the iPod, only manifest-listed podsync paths can be deleted. Played episodes
can leave a logical feed using `unplayed_only = true`; if Trash is enabled, audio
that is no longer selected anywhere is retained there until it falls outside the
global limit. Without Trash, it is eligible for normal managed-file cleanup.
Files outside podsync-managed paths are not deleted.

## Current Limitations

- Database migrations are forward-only. Downgrading podsync requires restoring
  a device backup made with the older version.
- An older protected podsync binary rejects a device database containing a
  migration version it does not understand. Keep computers sharing an iPod on
  compatible podsync versions.
- Released migration identifiers are immutable: never reuse or redefine a
  migration version after release.
- Automatic mounting and ejection are not implemented.
- Automatic detection requires a single mounted device in a standard location,
  or `PODSYNC_DEVICE_ROOT` for a non-standard location.
- Broader validation against real Rockbox playback and TagCache data remains.
