# podsync User Guide

Podsync is designed for iPods running Rockbox. Feed configuration and durable
podcast state stay on the device, so you can sync from different computers.

## Safety Model

Podsync searches direct child directories of `/media/<user>`,
`/run/media/<user>`, and `/Volumes` for one initialized device root containing
`Podsync/podsync.db`. It does not identify hardware, inspect Rockbox firmware, or
verify that a matching directory is a mounted filesystem. If no root or multiple
roots match, or the device is elsewhere, pass its root explicitly or set
`device.root` in the host config (see
[Host Configuration](#host-configuration)):

```bash
podsync status --device-root /media/ipod
```

Podsync does not mount or eject devices. Mount the device before running a
command; `install-device-config` initializes a new device.

Run a read-only device integrity check with:

```bash
podsync verify
```

This checks podsync's managed files without changing the device.

For route-specific first-sync instructions, see the
[README](../README.md#first-sync).
Sync deletes only paths in the managed-file manifest. It may replace files at
committed generated destinations; unrelated paths are left alone. A file at an
uncommitted generated media destination is refused rather than adopted or
overwritten. See [media ownership and interrupted sync recovery](device-media-ownership.md)
for the recovery behavior.

Podsync reuses existing podcast audio. Use `--repair-metadata` to inspect
existing MP3 tags and repair missing fields; new MP3 downloads are tagged
automatically. Each episode download is limited to 3 GiB by default; see
[Host Configuration](#host-configuration) to change that limit.
Podsync downloads up to four episodes concurrently, with at most one active
request per server; media processing and device copies are sequential.

## Host Configuration

Optional host settings belong to one computer, not the device. Copy
`host.template.toml` from the exact release matching an installer-installed
binary (see the [README installer template steps](../README.md#install)), from
the extracted release archive, or `configs/host.template.toml` from the source
checkout. Copy it to a working file. Edit it with a text editor, then validate
and install it explicitly:

```bash
podsync validate-host-config --config ./host.toml
podsync install-host-config --config ./host.toml
```

Podsync uses the operating system's user configuration directory: on Linux,
`$XDG_CONFIG_HOME/podsync/config.toml` or `~/.config/podsync/config.toml` when
`XDG_CONFIG_HOME` is unset; on macOS,
`~/Library/Application Support/podsync/config.toml`. This location does not
depend on the executable or current working directory. If no host config exists,
podsync uses built-in defaults and does not create one automatically.

`install-host-config` replaces the persistent host file only when explicitly
run. Installation formats the TOML and removes comments. Settings omitted from
the working file remain omitted; podsync applies built-in defaults when loading
the file. Keep an annotated working copy if you want to retain personal notes.
You can edit the persistent host file directly and validate that path before
relying on the changes. Use `install-host-config` to apply a validated working
copy.

Command-line options override host-config values for settings with a matching
flag. The temporary directory must be outside the device. Downloads are limited to
3 GiB each by default; host settings do not contain podcast or playback state.
Original episode downloads are cached on the host, up to 2 GiB by default; cache
contents are disposable.

| Setting | Host TOML key | Command-line override | Built-in default |
| --- | --- | --- | --- |
| Device root | `device.root` | `-d`, `--device-root PATH` | Search standard user directories for one initialized device root |
| Temporary directory parent | `temp.directory` | `-T`, `--temp-dir PATH` for sync/update | System temporary directory |
| Episode download limit | `downloads.max_size_mib` | `-m`, `--max-download-mib N` for sync/update | 3072 MiB (3 GiB) |
| Episode cache limit | `cache.max_size_mib` | — | 2048 MiB (2 GiB); `0` disables caching |

Precedence is command line, host config, then built-in default. Configured host
paths must be absolute, and the temporary directory must remain outside the
device.
The cache uses the platform's user cache directory at
`podsync/episode-cache-v1`; its size limit applies only to cached originals.
Episodes larger than the cache limit are downloaded normally and not retained.
Delete that cache directory while podsync is not running to clear it. Cache
entries are keyed by enclosure URL, type, and reported length, so a publisher
changing media bytes without changing those fields is not detected automatically.

## CLI Options

Long options use two dashes. The short forms are:

| Short | Long | Purpose |
| --- | --- | --- |
| `-h` | `--help` | Show help |
| `-V` | `--version` | Show version |
| `-d` | `--device-root` | Mounted device root |
| `-T` | `--temp-dir` | Host temporary-directory parent |
| `-m` | `--max-download-mib` | Per-episode download limit |
| `-n` | `--dry-run`, `--no-action` | Preview a sync without applying changes |
| `-r` | `--repair-metadata` | Check and repair existing MP3 tags |
| `-e` | `--extract-video-audio` | Extract audio from video responses |
| `-c` | `--config` | Input file for config validation/installation commands |
| `-q` | `--quiet` | Suppress podsync diagnostics and progress on stderr; preserve explicit stdout output |
| `-p` | `--plain` | `update` only: use append-only diagnostic output without animation or styling |

## Automation

Podsync commands are one-shot and can be run by a systemd service or timer. Run
the command as the user whose host configuration should apply, and ensure the
device is mounted before the command starts. If the service uses a non-standard
configuration directory, set the operating-system variable `XDG_CONFIG_HOME`.
For example, a service can run `podsync update`.

Commands return exit status `0` for complete success, `1` when a fatal error
prevents safe completion, and `2` when useful work completed but one or more
feeds or episodes failed. A partial `update` continues from the device's
persisted catalog, cache, and existing media where possible. If a failed feed
has no persisted episodes, podsync preserves its previous playlist and media
rather than treating the failure as an empty feed.

## Diagnostics and Terminal Output

`podsync update` automatically uses an inline progress display when stderr is
attached to a suitable terminal, `TERM` is not empty or `dumb`, and persistent
logging is available. The display summarizes the current work, including feed
updates, episode preparation, and copies to the device. Completed operations
remain in the terminal's scrollback, followed by a final summary and the
diagnostic log path.

When output is redirected or podsync runs non-interactively, such as under
systemd, diagnostics are printed as plain, append-only lines. Use
`podsync update --plain` (or `-p`) to select this output on an interactive
terminal too. Set `NO_COLOR` to disable color while keeping the live display.

The global `--quiet` (or `-q`) option suppresses diagnostics and progress on
stderr; explicit command output on stdout and exit statuses are unchanged.
Quiet takes precedence over plain. Diagnostic logs are still written when the
host log directory is available. These options change output only, not
synchronization behavior.

Each command invocation writes a separate host-side diagnostic log, including
short-lived and unsuccessful commands. Logs are independent of the episode
cache and are never stored on the device. Locations are:

- Linux: `$XDG_STATE_HOME/podsync/logs/`, or
  `~/.local/state/podsync/logs/` when `XDG_STATE_HOME` is unset or relative.
- macOS: `~/Library/Logs/podsync/`.

Podsync retains the ten most recent invocation logs globally across commands.
Active logs are not deleted; concurrent runs can temporarily leave more than
ten files. There is no secondary size limit. If a configured log location is
on the selected device, podsync rejects it and falls back to stderr rather than
writing diagnostics to the device.

For a failed update, use the `Diagnostic log` path in the interactive final
summary or the stderr failure output. With `-q, --quiet`, inspect the most recent
log directly, for example:

```bash
case "${XDG_STATE_HOME:-}" in
  /*) state_home="$XDG_STATE_HOME" ;;
  *) state_home="$HOME/.local/state" ;;
esac
ls -lt "$state_home/podsync/logs"
```

The log preserves detailed timestamped component diagnostics and redacts URL
credentials, query strings, and fragments. If persistent logging cannot be
created or written, podsync warns and continues without changing synchronization
exit-status behavior. Interrupted invocations retain records written before
termination; a hard kill may leave no final outcome record.

In unattended systemd use, stderr remains append-only and is captured by the
journal, while the same diagnostics are also written to the invocation log.
Logs belong to the service user, so configure its `HOME` and, if needed,
absolute `XDG_STATE_HOME`. `-q, --quiet` suppresses diagnostic stderr output and
therefore also suppresses those messages in the journal; the persistent log
continues to be written.

## Video-audio fallback

`-e`, `--extract-video-audio` is an optional fallback for episodes declared as audio
whose download URL returns video. It does not enable video feeds or change which
episodes are selected.

Enable it for one sync or update:

```bash
podsync sync --extract-video-audio
podsync update --extract-video-audio
```

The host needs `ffprobe` and `ffmpeg` on `PATH`. Podsync extracts audio on the
computer and transfers the audio to the device. If the video has no audio stream,
the tools are unavailable, or extraction fails, podsync warns and skips that
episode. Other episode-local download or processing failures are reported and
skipped while unrelated work continues. Host staging or device integrity
failures remain fatal.

## Device Configuration

The complete device configuration reference is `device.template.toml` in the
exact release matching an installer-installed binary (see the
[README installer template steps](../README.md#install)), in each extracted
release archive, or `configs/device.template.toml` in a source checkout. Copy it
to a working file and edit the TOML. The fully commented template has no active
subscriptions until you customize its examples; podsync has no interactive
subscription editor.

Validate the edited file, then explicitly install it:

```bash
podsync validate-device-config --config ./my-device.toml
podsync install-device-config --config ./my-device.toml --device-root /media/ipod
```

Installation initializes a new device or explicitly replaces its current
configuration, then reconciles configured sources into the device database. The
file is stored at `Podsync/podsync.toml`; device commands read it on each run, and
command-line overrides do not replace it. `install-device-config` normalizes
TOML and removes comments but preserves which keys were present; omitted settings
receive built-in behavior when loaded. Keep a working copy for comments and
notes. A complete, valid direct edit takes effect on the next command. Prefer
editing a working copy, validating, and installing it; do not edit the installed
file while a podsync operation is running.

The unmodified template is valid but has no sources or feeds. Installing it on
an existing device replaces that device's configuration with an empty one; it
does not preserve the previous subscriptions. The catalog records remain, but a
later sync can remove their now-unselected managed audio. Review the dry-run
before applying changes after a configuration replacement.

Add or remove sources and logical feeds by editing the working TOML. A source
defines an RSS URL; one or more logical feeds reference that source, and each
feed can select a different subset through its filters. A briefing section then
references a logical feed. Before removing a logical feed, remove or update any
briefing sections that reference it; before removing a source, remove or update
its logical feeds. Validation rejects dangling references. Validate and install
after edits. New sources are added to the device catalog; removing a source from
TOML stops refreshing and selecting it but retains its existing catalog records.
Previously managed audio may be removed by a later sync unless another feed or
Trash still selects it.

Generated device filename components are limited to 255 UTF-8 bytes. A logical
feed ID is also its media directory name; feed, briefing, and Trash titles
produce playlist filenames (including `.m3u8`). Validation rejects values that
would exceed those limits. Shorten the playlist title or logical feed ID in the
working TOML before syncing. Podsync does not automatically migrate paths when
you rename either value: a playlist title change gives the playlist a new path,
and changing the first configured logical feed ID for a source gives its media
a new directory. Committed media paths that still match an episode and are
usable remain reusable, including older long filenames on filesystems that
support them. Review the dry-run and keep a device backup when changing an ID or
playlist title used by existing paths.

The first configured logical feed owns the shared source's media directory.
Changing that feed ID or reordering partitions can move the expected paths:
managed files are not automatically migrated across directories. Old paths can
become obsolete and be removed by sync unless another feed or Trash still
selects them. Rockbox playback records are matched within the current directory,
so old playback evidence may be treated as unknown (and the episode as
unplayed). Review the dry-run and playback selection before applying the change;
the preview does not list every selected episode.

For a regular feed, filters run first, then `unplayed_only`, then `limit`. Podsync
selects the most recent eligible episodes; `order` controls their playlist order.
For example, `limit = 3` with `order = "oldest_first"` selects the three most
recent matches and lists them oldest to newest. A zero or omitted limit means no
limit. Valid orders are `newest_first` and `oldest_first`.

Feed and enclosure URLs must use HTTPS. Local and private network hosts are not
accepted.

`feed.order`, `briefing.section.order`, and `briefing.section.limit` are
required. Briefing section limits must be positive. A section uses its
referenced logical feed's source and filter, but its own order, limit, and
`unplayed_only` setting. It first chooses the section window, then removes
consumed episodes when `unplayed_only = true`; older episodes do not replace
those removed from the window. See the device template for every key and
constraint.

An archive feed still applies its filters, but ignores its own `limit` and
`unplayed_only` settings when selecting episodes. If any logical feed for a
source has `archive = true`, refresh retains that source's previously known
episodes. Other logical feeds partitioning the same source still apply their
own selection settings.

## Trash Playlist

An optional `[trash]` section keeps a limited list of episodes that are no
longer selected by any feed or briefing:

```toml
[trash]
title = "Recently Removed"
limit = 100
```

The title sets the playlist name; if omitted, it is `Trash`. The positive limit
is shared across all feeds.

Trash uses audio already on the device; it does not download extra episodes. An
episode still selected by any feed or briefing stays in its regular playlist.
Episodes that leave the active selection go to Trash, with the most recently
removed episodes first. Eligibility is based on the union of episodes selected
by all active feeds and briefings, regardless of playback state; ownership and
Trash retention limits still apply.

Only the configured number of episodes stays in Trash; older entries beyond
the limit become eligible for deletion. Enabling Trash can therefore remove
older managed audio beyond the limit. Review `sync --dry-run` before syncing
after changing Trash settings.

Changing `title` renames the playlist without changing its order. If the section
is removed, podsync keeps the last Trash playlist and its audio. Restore
`[trash]` to resume managing the list.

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

Each section uses its feed's content with its own order and episode limit. With
`unplayed_only = true`, a played or partially listened episode in the selected
window is omitted; an older episode does not take its place.

## Common Commands

Use the full workflow to fetch new episodes, sync playlists and audio, then
verify podsync-managed files:

```bash
podsync update
```

Preview changes:

```bash
podsync sync --dry-run
```

Dry-run reports selected-episode, playlist, Trash-retention, and managed-deletion
counts, plus Trash-add, Trash-retain, and managed-deletion paths. It previews
intended playlist, Trash, and managed-file changes without modifying the device,
but is not a per-episode transfer plan. It does not compare selected episodes
with existing device media or the host cache to determine download requirements,
check remote media availability, or download or convert media.
Actual sync results may differ if conditions change or media acquisition fails.
The host-side log is still written when available. With a configured temporary
directory, dry-run may create its parent and a per-run directory, which it
removes afterward.

Review the reported counts and paths before applying an acceptable plan:

```bash
podsync sync
```

`sync` uses episodes already in the device catalog; `refresh` fetches feeds
without syncing, and `update` refreshes, syncs, then verifies managed files. To
initialize or replace configuration, follow
[Device Configuration](#device-configuration).

Check feed and playback counts with `podsync status`. Manage the configured
source list by editing the device TOML file.

Run `podsync --help` or `podsync COMMAND --help` for options.

## CLI Compatibility

The next pre-1.0 minor release removes `reconcile`, `playlist`, `briefing`, and
`feed list`. These commands will be rejected, not redirected; update scripts
that invoke them before upgrading. `refresh` continues to reconcile configured
sources and fetch their feeds. `sync` and `update` generate all configured feed
and briefing playlists as part of synchronization. There is no podsync CLI
replacement for offline-only reconciliation, targeted playlist regeneration,
or direct catalog feed listing.

## Playback

Podsync uses Rockbox playback information to decide whether an episode has been
played. A playback-log entry showing at least 90% listened counts as a
completion. Once a completion appears in the available logs, the episode stays
played even if you later listen to only part of it. If the logs show only partial
listening, it remains eligible in a regular unplayed feed. Podsync gives playback
logs priority over Rockbox's Database play count; if there is no matching log
entry, it uses the Database count. With no usable information, it treats the
episode as unplayed.

Partially listened episodes still use up their place in `unplayed_only` briefing
sections; older episodes are not substituted. Enable Rockbox's playback log for
the best results.

New episodes play from generated playlists without a database update. To browse
them in Rockbox's Database menu, choose **Settings → General Settings → Database
→ Update Now**, unless using the optional marker integration for the
[HansMontana Rockbox fork](https://github.com/HansMontana/rockbox-ipod-mini-2g):

```toml
[integrations.rockbox]
tagcache_update_marker = true
```

`sync` and `update` request a database update after media changes when this is
enabled. Standard Rockbox ignores the option; manual **Update Now** remains
available. Podsync does not modify Rockbox's database itself.

## Version Compatibility

Computers sharing a device should use compatible podsync versions. An executable
rollback does not reverse device database or configuration changes. Back up the
device before downgrading across a persistent-format change; see the
[installation guide](installation.md#rollback).
