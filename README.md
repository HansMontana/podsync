# podsync

`podsync` synchronizes configured podcasts to a Rockbox iPod. Podcast state,
configuration, and generated playlists travel with the device; audio downloads
are staged temporarily on the host.

**Development disclosure:** This project is developed with AI-assisted tools,
including [OpenCode](https://github.com/anomalyco/opencode) and
[GitHub Copilot](https://github.com/features/copilot). The human project author
remains responsible for the project’s direction, review, and published changes.

Linux is the supported application platform. Experimental macOS CLI binaries
are also published. Podsync expects the iPod to be mounted already and does not
mount or eject it.

## Install

The installer supports a fresh installation and upgrades of an existing
`~/.local/bin/podsync`. The standalone `install-podsync.sh` release asset will
be available with the first release containing this feature. Download the
script before running it:

```bash
curl -fLO https://github.com/HansMontana/podsync/releases/latest/download/install-podsync.sh
bash install-podsync.sh
```

Run `bash install-podsync.sh` again later to check for and install upgrades. It
does not require root or a connected iPod, and it does not modify shell startup
files. If `~/.local/bin` is not on `PATH`, the installer prints instructions.
See the [installation guide](docs/installation.md) for platform support,
integrity limitations, recovery, and rollback details.

### Manual installation

To install manually, download the archive for your platform and
`checksums.txt` from [GitHub Releases](https://github.com/HansMontana/podsync/releases/latest).
Verify the archive before extracting it:

```bash
set -eu
artifact=podsync_VERSION_linux-amd64.tar.gz # replace VERSION and platform for your release
expected="$(awk -v name="$artifact" '$2 == name {print $1}' checksums.txt)"
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$artifact" | awk '{print $1}')"
else
  actual="$(shasum -a 256 "$artifact" | awk '{print $1}')"
fi
if [ -z "$expected" ] || [ "$actual" != "$expected" ]; then
  printf 'Checksum verification failed for %s\n' "$artifact" >&2
  exit 1
fi
tar -xzf "$artifact"
./podsync --version
```

Each archive contains the executable, `host.template.toml`,
`device.template.toml`, and a copy of the GPL license. The two templates are also
published as standalone, checksummed release assets. `checksums.txt` covers the
archives, both templates, and (for releases containing this feature) the
installer; verify a downloaded template using the same `expected`/`actual`
comparison above with its filename (without extracting it). A checksum verifies
integrity relative to the published checksum; it does not independently
authenticate a compromised release. macOS binaries are experimental, unsigned,
and not notarized; verify the checksum before opening one.

Alternatively, build from source with Go 1.26.0 or later:

```bash
go build -o podsync ./cmd/podsync
```

## First sync

1. Mount the iPod normally and identify its mount root (for example,
   `/media/ipod`). Podsync does not mount or eject devices.
2. Copy `device.template.toml` from the extracted release archive to a working
   location (from a source checkout, use `configs/device.template.toml`). Edit
   the copy with a text editor: uncomment the source and feed blocks you need,
   replace the placeholder URL and metadata, and add or remove feeds and sections
   directly in TOML. The unmodified template is valid but contains no active
   subscriptions; installing it replaces the device config with an empty one.
3. Validate the edited device configuration:

   ```bash
   ./podsync validate-device-config --config ./my-device.toml
   ```

4. Install the device configuration, then fetch feed data:

   ```bash
   ./podsync install-device-config --device-root /media/ipod --config ./my-device.toml
   ./podsync refresh --device-root /media/ipod
   ```

5. Preview selected files, Trash retention, and managed deletions:

   ```bash
   ./podsync sync --device-root /media/ipod --dry-run
   ```

6. If the plan is acceptable, apply it:

   ```bash
   ./podsync sync --device-root /media/ipod
   ```

Review the [sync safety and deletion behavior](docs/user-guide.md#safety-model)
before the first real sync. Only manifest-listed podsync paths are eligible for
deletion; generated destinations can be replaced. The iPod remains the
authoritative location for podsync state.

An opt-in video-audio fallback is available for audio-declared feeds whose
enclosure URLs return video. It is not support for subscribing to video feeds.
See [video-audio fallback](docs/user-guide.md#video-audio-fallback) for the
FFmpeg requirement and `--extract-video-audio` flag.

Optional per-computer defaults can be configured by copying `host.template.toml`
from the release archive (from a source checkout, use
`configs/host.template.toml`), editing the copy, and running
`./podsync validate-host-config --config ./host.toml` followed by
`./podsync install-host-config --config ./host.toml`. Host configuration is
stored in the operating system's user configuration directory; see the
[user guide](docs/user-guide.md#host-configuration). See
[examples](examples/) for the populated daily-briefing example, and the
[user guide](docs/user-guide.md) for configuration workflows, commands,
playback, diagnostic logs, terminal output, and limitations. Build and
development checks are in
[CONTRIBUTING.md](CONTRIBUTING.md).

Interactive `podsync update` shows inline progress when stderr is a suitable
terminal. Use `podsync update -p, --plain` to force append-only output, or
`-q, --quiet` to suppress podsync diagnostics on stderr while preserving
explicit stdout results. Every invocation writes a host-side diagnostic log
when the platform log directory is available. See
[diagnostics and terminal output](docs/user-guide.md#diagnostics-and-terminal-output)
for log locations, retention, and troubleshooting.

## Architecture

The intended state boundary is:

```text
host
  | read state and feed data
  v
calculate a sync plan
  |
  v
host-side temporary downloads and processing
  |
  v
iPod: final audio, playlists, configuration, and podsync database
```

The host may lose caches and staging files without losing authoritative
podcast state.

## Development

Use Go 1.26.0 or later. Run the test suite and static checks:

```bash
go test -count=1 ./...
go vet ./...
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for build, formatting, and development
instructions.

## Releases

Releases use semantic-version tags and publish Linux amd64/arm64 and macOS Intel
and Apple Silicon archives, standalone configuration templates, and (for
releases containing this feature) the version-independent `install-podsync.sh`
installer, all covered by SHA-256 checksums. The macOS artifacts are
experimental CLI builds. Prebuilt binaries include SQLite and require no
separate Go, C compiler, or SQLite installation. Checksums help detect
corruption but do not independently authenticate a compromised release source.
Installation and archive verification instructions are above; detailed release
notes are on the
[releases page](https://github.com/HansMontana/podsync/releases).

## License

Copyright (C) 2026 HansMontana

`podsync` is licensed under the GNU General Public License, version 3 or any
later version. See `LICENSE` for the complete license text.
