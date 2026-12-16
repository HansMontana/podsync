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
`~/.local/bin/podsync`. Download the standalone `install-podsync.sh` script
before running it:

```bash
installer="$HOME/install-podsync.sh"
curl -fL \
  https://github.com/HansMontana/podsync/releases/latest/download/install-podsync.sh \
  -o "$installer"
bash "$installer"
```

The executable is installed at `$HOME/.local/bin/podsync`. The installer does
not require root or a connected iPod and does not modify shell startup files. If
`~/.local/bin` is not on `PATH`, follow the instructions it prints. For the
current shell, you can also run `export PATH="$HOME/.local/bin:$PATH"`; add that
line to your shell startup file to use `podsync` in future sessions. The
commands below use the full executable path; after adding it to `PATH`, you can
set `PODSYNC=podsync` instead. Run the installer again later to check for and
install upgrades.

The installer prints template links, but does not download the templates. To
obtain templates and `checksums.txt` from the exact release used by the installed
binary, run:

```bash
set -eu
PODSYNC="$HOME/.local/bin/podsync"
VERSION="$("$PODSYNC" --version | awk '{print $2}')"
TEMPLATE_DIR="$HOME/podsync-templates-$VERSION"
RELEASE_URL="https://github.com/HansMontana/podsync/releases/download/$VERSION"
mkdir -p "$TEMPLATE_DIR"
for asset in device.template.toml host.template.toml checksums.txt; do
  curl -fL "$RELEASE_URL/$asset" -o "$TEMPLATE_DIR/$asset"
done

for asset in device.template.toml host.template.toml; do
  expected="$(awk -v name="$asset" '$2 == name {print $1}' "$TEMPLATE_DIR/checksums.txt")"
  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum "$TEMPLATE_DIR/$asset" | awk '{print $1}')"
  else
    actual="$(shasum -a 256 "$TEMPLATE_DIR/$asset" | awk '{print $1}')"
  fi
  if [ -z "$expected" ] || [ "$actual" != "$expected" ]; then
    printf 'Checksum verification failed for %s\n' "$asset" >&2
    exit 1
  fi
done

DEVICE_TEMPLATE="$TEMPLATE_DIR/device.template.toml"
HOST_TEMPLATE="$TEMPLATE_DIR/host.template.toml"
```

The release executable prints `podsync` followed by its version (for example,
`podsync v0.4.0`); the commands above use that versioned release URL so each
template is checked against the matching release's checksum file. The device
template is needed for first use. The host template is optional; use it only if
you want per-computer settings. Continue with
[First sync](#first-sync) in the same shell, or set `PODSYNC`, `DEVICE_TEMPLATE`,
and `HOST_TEMPLATE` to these paths in a later shell.

See the [installation guide](docs/installation.md) for platform support,
integrity limitations, recovery, and rollback details.

### Manual installation

Choose a release tag and the archive for your platform from
[GitHub Releases](https://github.com/HansMontana/podsync/releases). This example
uses Linux amd64; use `linux-arm64`, `darwin-amd64`, or `darwin-arm64` as
appropriate. The macOS binaries are experimental. Set `release` to the exact
tag you selected and download the archive and checksum file from that same
versioned release:

```bash
set -eu
release=vX.Y.Z # replace with the selected release tag, including the v
target=linux-amd64
release_dir="$HOME/Downloads/podsync-$release"
release_url="https://github.com/HansMontana/podsync/releases/download/$release"
archive="podsync_${release#v}_${target}.tar.gz"
mkdir -p "$release_dir"
curl -fL "$release_url/$archive" -o "$release_dir/$archive"
curl -fL "$release_url/checksums.txt" -o "$release_dir/checksums.txt"

expected="$(awk -v name="$archive" '$2 == name {print $1}' "$release_dir/checksums.txt")"
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$release_dir/$archive" | awk '{print $1}')"
else
  actual="$(shasum -a 256 "$release_dir/$archive" | awk '{print $1}')"
fi
if [ -z "$expected" ] || [ "$actual" != "$expected" ]; then
  printf 'Checksum verification failed for %s\n' "$archive" >&2
  exit 1
fi
tar -xzf "$release_dir/$archive" -C "$release_dir"
"$release_dir/podsync" --version

PODSYNC="$release_dir/podsync"
DEVICE_TEMPLATE="$release_dir/device.template.toml"
HOST_TEMPLATE="$release_dir/host.template.toml"
```

Each archive contains the executable, `host.template.toml`,
`device.template.toml`, and a copy of the GPL license. `checksums.txt` covers
the archives, both standalone templates, and (for releases containing this
feature) the installer. The standalone templates can also be downloaded from
that same versioned release; the installer route above demonstrates downloading
them with their matching checksum file and verifying them by filename. A
checksum verifies integrity relative to the published checksum; it does not
independently authenticate a compromised release. macOS binaries are
experimental, unsigned, and not notarized; verify the checksum before opening
one.

Alternatively, build from source with Go 1.26.0 or later:

```bash
set -eu
repo="$HOME/src/podsync" # set this to the absolute path of your checkout
go -C "$repo" build -o "$repo/podsync" ./cmd/podsync
PODSYNC="$repo/podsync"
DEVICE_TEMPLATE="$repo/configs/device.template.toml"
HOST_TEMPLATE="$repo/configs/host.template.toml"
"$PODSYNC" --version
```

The source build uses the templates in that checkout's `configs/` directory.
No release download or checksum applies to a locally built executable.

## First sync

The installation steps above set `PODSYNC`, `DEVICE_TEMPLATE`, and `HOST_TEMPLATE`
to absolute paths for each route. Run the command blocks below in the same shell
so their variables remain set; in a new shell, assign them to the paths shown
for your route. The commands work from any current directory.

Copy and edit the device template, then validate it:

```bash
device_config="$HOME/my-device.toml"
cp "$DEVICE_TEMPLATE" "$device_config"
# Edit the copy: enable the source and feed blocks you need, replace placeholders,
# and configure the feeds and sections in TOML.
"$PODSYNC" validate-device-config --config "$device_config"
```

The unmodified template is valid but has no active subscriptions. Installing it
replaces the device configuration with an empty one. If you want host-specific
settings, edit, validate, and explicitly install the optional host template:

```bash
host_config="$HOME/my-host.toml"
cp "$HOST_TEMPLATE" "$host_config"
# Edit the host settings you want to use.
"$PODSYNC" validate-host-config --config "$host_config"
"$PODSYNC" install-host-config --config "$host_config"
```

Mount the iPod normally and set `device_root` to its mount root (for example,
`/media/ipod`). Podsync does not mount or eject devices. Explicitly install the
device configuration and refresh feeds:

```bash
device_root=/media/ipod # replace with the mounted iPod root
"$PODSYNC" install-device-config --device-root "$device_root" --config "$device_config"
"$PODSYNC" refresh --device-root "$device_root"
```

Preview the sync:

```bash
"$PODSYNC" sync --device-root "$device_root" --dry-run
```

The preview reports selected-episode and playlist counts, Trash-retention and
managed-deletion counts, and individual Trash-add, Trash-retain, and managed
deletion paths. It does not enumerate every selected episode or establish which
episodes will be downloaded versus reused. Dry-run does not apply sync changes
to the device, but the command can still write its normal host-side diagnostic
log and create the configured temporary-directory parent if needed, then create
and remove a per-run temporary directory beneath it.

Review the reported counts and paths before proceeding. When the plan is
acceptable, apply the sync:

```bash
"$PODSYNC" sync --device-root "$device_root"
```

Review the [sync safety and deletion behavior](docs/user-guide.md#safety-model)
before the first real sync. Only manifest-listed podsync paths are eligible for
deletion; generated destinations can be replaced. The iPod remains the
authoritative location for podsync state.

An opt-in video-audio fallback is available for audio-declared feeds whose
enclosure URLs return video. It is not support for subscribing to video feeds.
See [video-audio fallback](docs/user-guide.md#video-audio-fallback) for the
FFmpeg requirement and `--extract-video-audio` flag.

Optional host configuration is stored in the operating system's user
configuration directory; see the [user guide](docs/user-guide.md#host-configuration).
See [examples](examples/) for the populated daily-briefing example, and the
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
