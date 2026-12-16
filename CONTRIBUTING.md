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
require a mounted device or live podcast feeds. The live-feed workflow is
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

## Versioning

Release tags use stable `vMAJOR.MINOR.PATCH` versions with no leading zeroes,
prerelease suffixes, or build metadata. The release workflow checks this format.

Podsync is currently pre-1.0. While the major version is `0`, use patch releases
for compatible fixes and increment the minor version for new features or
breaking changes. Treat the CLI, TOML configuration, supported platforms, and
persisted device state as compatibility concerns. Explain breaking changes and
required migrations in the release notes. Reaching `1.0.0` is an explicit
stability commitment; after that, use major versions for breaking changes,
minor versions for backward-compatible features, and patch versions for
backward-compatible fixes. Changes that do not affect a released product do
not need a release.

## Release checklist

When preparing a release:

- Review generated release notes and add user-facing highlights where useful.
- Add `docs/releases/<tag>.md` when curated notes or upgrade instructions are
  needed; the release workflow uses it when present.
- Call out migration, compatibility, or platform changes that affect users.
- Confirm release artifacts include the executable and license and pass the
  release smoke checks.
- The release workflow runs CI on the tagged commit before creating a draft,
  then verifies the draft assets with the release smoke checks.
- After all smoke checks pass, review the draft notes and assets and approve the
  `release` environment deployment. The workflow publishes the draft after
  approval; do not publish it directly from the GitHub release page before the
  checks pass.

The repository's `release` GitHub Environment must have a required reviewer
configured. Allow self-review when the person who starts a release is also its
reviewer, and disable administrator bypass of environment protection rules.
