# Development

Podsync is a Go application. Go 1.26.0 or later is required.

Build and run the standard checks from the repository root:

```bash
go build ./...
go fmt ./...
go test -count=1 ./...
go vet ./...
git diff --check
```

The standard tests use synthetic data and temporary directories; they do not
require a mounted iPod or live podcast feeds. The live-feed workflow is
opt-in, makes external network requests, and uses `PODSYNC_REAL_FEEDS` as a
test-only opt-in (it is not a podsync runtime setting):

```bash
PODSYNC_REAL_FEEDS=1 go test -count=1 ./cmd/podsync -run TestRealFeedCLIWorkflow
```

Issues and pull requests can be opened through the repository's GitHub page.
For project architecture, device-state constraints, persistence, migrations,
and testing guidance, see [`AGENTS.md`](AGENTS.md).

## Release builds

Release binaries are built with `CGO_ENABLED=0` and use `modernc.org/sqlite`, a
pure-Go SQLite driver. This keeps cross-compilation independent of target C
toolchains and native SQLite installations. The optional video-audio fallback
is separate and requires host-installed FFmpeg and ffprobe; see the user guide.

## Release checklist

When preparing a release:

- Review generated release notes and add user-facing highlights where useful.
- Add `docs/releases/<tag>.md` when curated notes or upgrade instructions are
  needed; the release workflow uses it when present.
- Call out migration, compatibility, or platform changes that affect users.
- Confirm release artifacts include the executable and license and pass the
  release smoke checks.
