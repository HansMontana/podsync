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
command; `config install` initializes a new device.

Run a read-only device integrity check with:

```bash
podsync verify
```

This checks podsync's managed files without changing the device.

Before the first real sync:

1. Mount the iPod normally.
2. Check the mount path and device contents.
3. Install a valid device configuration with `config install`.
4. Run `sync --dry-run` (or `sync --no-action`).
5. Review the episodes to add or keep, Trash entries, and files to remove.
6. Run `sync` only after the plan is acceptable.

Podsync reuses existing podcast audio. Use `--repair-metadata` if you want it to
inspect existing MP3 tags and repair missing fields; new MP3 downloads are tagged
automatically. Each episode download is limited to 5 GiB by default; see
[Host Configuration](#host-configuration) to change that limit.

Podsync only deletes files it manages. Your music and other files outside its
podcast and playlist folders are left alone. Review `sync --dry-run` before
applying a plan that includes deletions. Sync also updates podsync-generated
podcast and playlist files to match the current configuration.

## Build

For release downloads and checksum verification, see the [README](../README.md).
To build from source, install Go 1.26.0 or later and run:

```bash
go build -o podsync ./cmd/podsync
```

## Host Configuration

Optional host settings belong to one computer, not the iPod. Podsync uses the
operating system's user configuration directory: on Linux,
`$XDG_CONFIG_HOME/podsync/config.toml` or `~/.config/podsync/config.toml`; on
macOS, `~/Library/Application Support/podsync/config.toml`. This location does
not depend on the executable or current working directory. The file is optional;
if absent, podsync uses built-in defaults and does not create it automatically.

Example:

```toml
[device]
root = "/media/ipod"

[temp]
directory = "/mnt/large-disk/podsync-temp"

[downloads]
max_size_mib = 5120

[cache]
max_size_mib = 2048
```

Command-line options override host-config values for settings with a matching
flag. The temporary directory must be outside the iPod. Downloads are limited to
5 GiB each by default; host settings do not contain podcast or playback state.
Original episode downloads are cached on the host, up to 2 GiB by default; cache
contents are disposable.

| Setting | Host TOML key | Command-line override | Built-in default |
| --- | --- | --- | --- |
| Device root | `device.root` | `-d`, `--device-root PATH` | Detect one mounted device in a standard location |
| Temporary directory parent | `temp.directory` | `-T`, `--temp-dir PATH` | System temporary directory |
| Episode download limit | `downloads.max_size_mib` | `-m`, `--max-download-mib N` | 5120 MiB (5 GiB) |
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
| `-c` | `--config` | Configuration file path |
| `-i` | `--id` | Feed or briefing ID |
| `-u` | `--url` | Source feed URL |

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

Validate a device configuration file, then explicitly install it:

```bash
podsync validate-config --config ./configs/briefing.toml
podsync config install --config ./configs/briefing.toml --device-root /media/ipod
```

Installation writes the validated configuration to:

```text
Podsync/podsync.toml
```

Device commands read this iPod-local file. `--config` is accepted only by
`validate-config` and the explicit `config install` command. Ordinary command
overrides never replace persistent configuration. `feed add` and `feed remove`
are explicit device-configuration editing operations and persist their changes.

To initialize a device, run `config install` with the desired TOML file. The
command also reconciles its source feeds into the device database. After
installation, commands such as `reconcile`, `refresh`, `sync`, and `update` use
the device-local config.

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

Feed and enclosure URLs must use HTTPS. Local and private network hosts are not
accepted.

`limit = 0` or an omitted limit means no limit. Valid ordering values are
`newest_first` and `oldest_first`.

`feed.order`, `briefing.section.order`, and `briefing.section.limit` are
required. A briefing section uses its referenced logical feed's source and
filter, but uses its own ordering, limit, and `unplayed_only` setting.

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
without syncing, or `update` to do both. To initialize or replace the device
configuration, explicitly install it:

```bash
podsync config install --config ./my-podcasts.toml
```

Check feed and playback counts with `podsync status`. Add a source with
`podsync feed add`; then add a corresponding logical `[[feed]]` entry to the
device configuration before refreshing and syncing. Remove a source with
`podsync feed remove --id ID`; removal is rejected while a logical feed still
uses it. Previously managed audio is cleaned up by a later sync.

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
