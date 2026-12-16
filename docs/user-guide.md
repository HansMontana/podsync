# podsync User Guide

`podsync` synchronizes configured podcasts to a Rockbox iPod. Feed settings and
podcast state stay on the iPod, so you can sync it from different computers.

## Safety Model

Podsync can detect a single mounted device in standard user mount locations.
Pass the mounted device root explicitly when more than one device is present
or when the mount is non-standard. To persist a non-standard root for this
computer, set `device.root` in the host config (see
[Host Configuration](#host-configuration)):

```bash
podsync status --device-root /media/hansmontana/HANSPOD
```

Podsync does not mount or eject devices. Mount the iPod before running a
command; `install-device-config` initializes a new device.

Run a read-only device integrity check with:

```bash
podsync verify
```

This checks podsync's managed files without changing the device.

Before the first real sync:

1. Mount the iPod normally.
2. Check the mount path and device contents.
3. Edit, validate, and install a device configuration with
   `install-device-config`.
4. Run `refresh` to fetch the configured RSS feeds.
5. Run `sync --dry-run` (or `sync --no-action`).
6. Review its selected-episode and playlist counts, Trash-retention and
   managed-deletion counts, and the listed Trash-add, Trash-retain, and managed
   deletion paths. It does not list every selected episode or determine which
   episodes will be downloaded versus reused.
7. Run `sync` only after the plan is acceptable.

Dry-run does not download media or apply sync changes to the device. It still
uses the normal host-side invocation logging when available. If `--temp-dir` or
`temp.directory` is configured, sync may create the temporary-directory parent
if needed, then create and remove a per-run temporary directory beneath it.

Podsync reuses existing podcast audio. Use `--repair-metadata` if you want it to
inspect existing MP3 tags and repair missing fields; new MP3 downloads are tagged
automatically. Each episode download is limited to 3 GiB by default; see
[Host Configuration](#host-configuration) to change that limit.
Podsync prepares episodes in chunks of at most 100 episodes or an estimated
3 GiB of media. It downloads up to four episodes concurrently, with at most one
active request per server. Media processing and transfers to the iPod remain
sequential.

Podsync only deletes files it manages. Your music and other files outside its
podcast and playlist folders are left alone. Review `sync --dry-run` before
applying a plan that includes deletions. Sync also updates podsync-generated
podcast and playlist files to match the current configuration.

## Build

For release downloads and checksum verification, see the [README](../README.md).
To build from source, install Go 1.26.0 or later and run this from the root of
the checkout (the directory containing `go.mod`):

```bash
go build -o podsync ./cmd/podsync
```

This writes the executable to `podsync` in the checkout root.

## Host Configuration

Optional host settings belong to one computer, not the iPod. Copy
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
relying on the changes. Use the installer when applying a validated working copy.

Command-line options override host-config values for settings with a matching
flag. The temporary directory must be outside the iPod. Downloads are limited to
3 GiB each by default; host settings do not contain podcast or playback state.
Original episode downloads are cached on the host, up to 2 GiB by default; cache
contents are disposable.

| Setting | Host TOML key | Command-line override | Built-in default |
| --- | --- | --- | --- |
| Device root | `device.root` | `-d`, `--device-root PATH` | Detect one initialized mounted device in a standard location |
| Temporary directory parent | `temp.directory` | `-T`, `--temp-dir PATH` for sync/update | System temporary directory |
| Episode download limit | `downloads.max_size_mib` | `-m`, `--max-download-mib N` for sync/update | 3072 MiB (3 GiB) |
| Episode cache limit | `cache.max_size_mib` | — | 2048 MiB (2 GiB); `0` disables caching |

Precedence is command line, host config, then built-in default. Configured host
paths must be absolute, and the temporary directory must remain outside the iPod.
The `[temp]` table replaces `[staging]`; the old config table and both
`-staging`/`--staging` flags are rejected. Likewise, the old `-verify-media` and
`--verify-media` options are not accepted; use `--repair-metadata` instead.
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
| `-i` | `--id` | Feed or briefing ID |
| `-q` | `--quiet` | Suppress podsync diagnostics and progress on stderr; preserve explicit stdout output |
| `-p` | `--plain` | `update` only: use append-only diagnostic output without animation or styling |

For unchanged long options, the previous single-dash spelling remains accepted
for existing scripts. Renamed options listed above do not accept their old names.

## Automation

Podsync commands are one-shot and can be run by a systemd service or timer. Run
the command as the user whose host configuration should apply, and ensure the
iPod is mounted before the command starts. If the service uses a non-standard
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
updates, episode preparation, and copies to the iPod. Completed operations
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
cache and are never stored on the iPod. Locations are:

- Linux: `$XDG_STATE_HOME/podsync/logs/`, or
  `~/.local/state/podsync/logs/` when `XDG_STATE_HOME` is unset or relative.
- macOS: `~/Library/Logs/podsync/`.

Podsync retains the ten most recent invocation logs globally across commands.
Active logs are not deleted; concurrent runs can temporarily leave more than
ten files. There is no secondary size limit. If a configured log location is
on the selected iPod, podsync rejects it and falls back to stderr rather than
writing diagnostics to the device.

For a failed update, use the `Diagnostic log` path in the interactive final
summary or the stderr failure output. With `-q, --quiet`, inspect the most recent log directly,
for example:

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
computer and transfers the audio to the iPod. If the video has no audio stream,
the tools are unavailable, or extraction fails, podsync warns and skips that
episode. Other episode-local download or processing failures are reported and
skipped while unrelated work continues. Host staging or device integrity
failures remain fatal.

## Device Configuration

The complete device configuration reference is `device.template.toml` in the
exact release matching an installer-installed binary (see the
[README installer template steps](../README.md#install)), in each extracted
release archive, or `configs/device.template.toml` in a source checkout. Copy it
to a working file and edit the TOML with a text editor. The template is fully
commented, so it has no active subscriptions until you uncomment and customize
the example blocks. Sources, logical feeds, filters, briefings, Trash, and
Rockbox settings are all managed in this file; there is no subscription editor
or interactive configuration interface.

Validate the edited file, then explicitly install it:

```bash
podsync validate-device-config --config ./my-device.toml
podsync install-device-config --config ./my-device.toml --device-root /media/ipod
```

Installation writes the validated configuration to:

```text
Podsync/podsync.toml
```

Installation initializes a new device or explicitly replaces its current
configuration, then reconciles configured sources into the device database.
Device commands subsequently read `Podsync/podsync.toml`; command-line overrides
do not replace persistent configuration. The installer writes standardized TOML
and strips comments, but preserves which keys were present in the input: omitted
settings remain omitted and receive their built-in behavior when loaded. Keep a
working copy if you want to retain comments and notes.

Device commands read the installed file on each run, so an externally edited
device file takes effect once it is complete and valid. Editing a working copy,
validating it, then installing it is the recommended workflow; do not edit the
installed file while a podsync operation is running.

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

For a regular feed, filters are applied first. If `unplayed_only = true`, played
episodes are excluded next, and `limit` is applied to the remaining episodes.
Podsync chooses the most recent eligible episodes for the storage limit; `order`
controls how that chosen set is arranged in its playlist. For example, with a
limit of three and `order = "oldest_first"`, it selects the three most recent
matching episodes and lists those three from oldest to newest. A zero or omitted
feed limit means no limit. Valid order values are `newest_first` and
`oldest_first`.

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

Trash uses audio already on the iPod; it does not download extra episodes. An
episode still selected by any feed or briefing stays in its regular playlist.
Episodes that leave the active selection go to Trash, with the most recently
removed episodes first.

Only the configured number of episodes stays in Trash; older entries beyond
the limit become eligible for deletion. Enabling Trash can therefore remove
older managed audio beyond the limit. Review `sync --dry-run` before the first
sync; it lists Trash additions and files to be deleted.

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

Preview changes before applying them:

```bash
podsync sync --dry-run
podsync sync
```

`sync` uses episodes already stored on the iPod; use `refresh` to fetch feeds
without syncing, or `update` to do both. To initialize or replace device
configuration, edit a working TOML file, validate it, and explicitly install it:

```bash
podsync validate-device-config --config ./my-device.toml
podsync install-device-config --config ./my-device.toml
```

Check feed and playback counts with `podsync status`. `podsync feed list` lists
sources in the device catalog, including historical records no longer present in
the current TOML. Manage the configured source list by editing the TOML file.

Use `podsync playlist --id FEED` or `podsync briefing --id BRIEFING` to regenerate
one playlist. Run `podsync --help` or `podsync COMMAND --help` for all options.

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

## Storage and Deletion

Podcast settings and feed information stay on the iPod. A normal feed refresh
tracks the episodes currently available from its RSS feed; `archive = true`
keeps known older episodes too. Downloads are staged on the computer before
they are copied to the iPod.

Podsync only deletes audio it manages. With Trash enabled, episodes no longer
selected by any feed or briefing stay available until they exceed the Trash
limit. Without Trash, they can be removed on the next sync. Your other iPod
files are left alone.

## Current Limitations

- Automatic mounting and ejection are not implemented.
- Automatic detection requires a single mounted device in a standard location,
  otherwise set `device.root` in host config or pass `--device-root PATH`.
- Computers sharing an iPod should use compatible podsync versions. Downgrading
  requires restoring a backup made with the older version.
