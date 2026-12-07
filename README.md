# podsync

`podsync` synchronizes configured podcasts to a Rockbox iPod. Podcast state,
configuration, and generated playlists travel with the device; audio downloads
are staged temporarily on the host.

Linux is the supported application platform. Experimental macOS CLI binaries
are also published; daemon mode is Linux-only. Podsync expects the iPod to be
mounted already and does not mount or eject it.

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
opening one. See the [user guide](docs/user-guide.md#build) for details.

Alternatively, build from source with Go 1.25.7 or later:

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
   ./podsync validate-config -config ./my-podcasts.toml
   ```

4. Initialize/update the device configuration, then fetch feed data:

   ```bash
   ./podsync reconcile -device-root /media/ipod -config ./my-podcasts.toml
   ./podsync refresh -device-root /media/ipod
   ```

5. Preview the selected files and managed deletions:

   ```bash
   ./podsync sync -device-root /media/ipod -dry-run
   ```

6. If the plan is acceptable, apply it:

   ```bash
   ./podsync sync -device-root /media/ipod
   ```

Review the [sync safety and deletion behavior](docs/user-guide.md#safety-model)
before the first real sync. Only manifest-listed podsync paths are eligible for
deletion; generated destinations can be replaced. The iPod remains the
authoritative location for podsync state.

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

Requirements:

- Go 1.25.7 or later
- Linux is the currently supported application platform

Run the tests:

```bash
go test -count=1 ./...
```

The CLI can detect one mounted device in standard user mount locations. Pass an
explicit root when more than one device is mounted or when using a non-standard
mount:

```bash
podsync refresh -device-root /media/ipod -config ./configs/briefing.toml
podsync feed list -device-root /media/ipod
podsync sync -device-root /media/ipod -dry-run
```

For a configured device, `update` combines refresh, sync, deep verification of
selected existing MP3s, and final device verification. Use
`-skip-verify-media` to skip deep existing-MP3 metadata verification:

```bash
podsync update
podsync update -skip-verify-media
```

## Releases

Releases use semantic-version tags and publish Linux amd64/arm64 and macOS Intel
and Apple Silicon archives with SHA-256 checksums. The macOS artifacts are
experimental CLI builds; daemon mode remains Linux-only. Release builds disable
CGO. Verify the checksum before extracting or running an archive. Checksums
help detect corruption but do not independently authenticate a compromised
release source.

Show the version of a local build:

```bash
podsync version
podsync --version
```

For all release downloads, compare the archive's SHA-256 hash with the matching
entry in `checksums.txt` before opening it. The release workflow builds all
artifacts with CGO disabled.

`sync` uses already refreshed episode state. For new content, use
`reconcile` or `feed add`, then configure a logical `[[feed]]` entry, then
`refresh` and `sync`. Refresh fetches up to four sources concurrently and saves
the refreshed device state as one batch.

Linux daemon mode waits for an initialized, already-mounted device and runs one
`update` per mount session. It does not mount or eject devices. See the user
guide for the systemd service example and container deployment notes.

Format and verify a change:

```bash
go fmt ./...
go test -count=1 ./...
go vet ./...
git diff --check
```

Normal syncs inspect selected existing MP3 tags and repair missing metadata.
Use `-skip-verify-media` to use fast filesystem checks only. Large transfers
are processed in batches targeting 5 GiB or 200 episodes, whichever comes
first. `podsync verify` checks all manifest-managed files without changing the
device. CLI logs use timestamped `INFO`, `WARN`, and `ERROR` lines on stderr;
help text remains plain command output.

## AI and agentic development disclosure

This project has been developed with agentic assistance through OpenCode.
AI assistance has primarily used OpenAI GPT-5.6 models, including GPT-5.6
Luna and GPT-5.6 Luna Fast. Other OpenAI models may also have been used.

The human project author remains responsible for the project’s direction,
review, and published changes.

## License

Copyright (C) 2026 HansMontana

`podsync` is licensed under the GNU General Public License, version 3 or any
later version. See `LICENSE` for the complete license text.
