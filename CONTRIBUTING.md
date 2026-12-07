# Development

Podsync is a Go application. Go 1.25.7 or later is required.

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
opt-in and makes external network requests:

```bash
PODSYNC_REAL_FEEDS=1 go test -count=1 ./cmd/podsync -run TestRealFeedCLIWorkflow
```

Issues and pull requests can be opened through the repository's GitHub page.
For project architecture, device-state constraints, persistence, migrations,
and testing guidance, see [`AGENTS.md`](AGENTS.md).

## Release checklist

When preparing a release:

- Review generated release notes and add user-facing highlights where useful.
- Call out migration, compatibility, or platform changes that affect users.
- Confirm release artifacts include the executable and license and pass the
  release smoke checks.
