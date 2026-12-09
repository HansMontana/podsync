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

Download the archive for your platform from
[GitHub Releases](https://github.com/HansMontana/podsync/releases/latest).
Download the archive for your platform and `checksums.txt` from the same
release. Verify the archive before extracting it:

```bash
artifact=podsync_0.1.2_linux-amd64.tar.gz # replace with your release and platform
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

Archives contain the executable and a copy of the GPL license. macOS binaries
are experimental, unsigned, and not notarized; verify the checksum before
opening one.

Alternatively, build from source with Go 1.26.0 or later:

```bash
go build -o podsync ./cmd/podsync
```

## First sync

1. Mount the iPod normally and identify its mount root (for example,
   `/media/ipod`). Podsync does not mount or eject devices.
2. Copy `configs/briefing.toml` to a working location and replace its example
   RSS URL and feed settings with your own. The checked-in file is a template,
   not a working podcast subscription.
3. Validate the adapted configuration:

   ```bash
   ./podsync validate-config --config ./my-podcasts.toml
   ```

4. Install the device configuration, then fetch feed data:

   ```bash
   ./podsync config install --device-root /media/ipod --config ./my-podcasts.toml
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

Optional per-computer defaults for the device root, temporary directory, download
limit, and cache are described in the [user guide](docs/user-guide.md#host-configuration).
See the [user guide](docs/user-guide.md) for configuration, commands, playback,
and limitations. See [examples](examples/) for configuration patterns. Build
and development checks are in [CONTRIBUTING.md](CONTRIBUTING.md).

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
and Apple Silicon archives with SHA-256 checksums. The macOS artifacts are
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
