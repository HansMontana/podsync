#!/usr/bin/env bash
set -euo pipefail
LC_ALL=C
export LC_ALL

if [ "$#" -ne 5 ]; then
	printf 'usage: %s DIST TAG TARGET OS ARCH\n' "$0" >&2
	exit 2
fi

DIST="$1"
TAG="$2"
TARGET="$3"
FAKE_OS="$4"
FAKE_MACHINE="$5"
VERSION="${TAG#v}"
ARCHIVE="podsync_${VERSION}_${TARGET}.tar.gz"
TEST_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/podsync-release-installer.XXXXXX")"
trap 'rm -rf "$TEST_ROOT"' EXIT

for asset in "$ARCHIVE" install-podsync.sh host.template.toml device.template.toml checksums.txt; do
	[ -s "$DIST/$asset" ] || {
		printf 'required release asset missing: %s\n' "$asset" >&2
		exit 1
	}
done

hash_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{ print tolower($1) }'
	else
		shasum -a 256 "$1" | awk '{ print tolower($1) }'
	fi
}

for asset in "$ARCHIVE" install-podsync.sh host.template.toml device.template.toml; do
	expected="$(awk -v wanted="$asset" '$2 == wanted { count++; hash = tolower($1) } END { if (count != 1) exit 1; print hash }' "$DIST/checksums.txt")"
	[ "$(hash_file "$DIST/$asset")" = "$expected" ] || {
		printf 'release checksum mismatch: %s\n' "$asset" >&2
		exit 1
	}
done

HOME="$TEST_ROOT/home"
FAKE_BIN_DIR="$TEST_ROOT/fake-bin"
FAKE_RELEASE_DIR="$TEST_ROOT/release"
mkdir -p "$HOME/.config/podsync" "$HOME/.cache/podsync" \
	"$HOME/.local/state/podsync/logs" "$HOME/Library/Application Support/podsync" \
	"$HOME/Library/Caches/podsync" "$HOME/Library/Logs/podsync" \
	"$FAKE_BIN_DIR" "$FAKE_RELEASE_DIR"
printf 'config sentinel\n' > "$HOME/.config/podsync/config.toml"
printf 'cache sentinel\n' > "$HOME/.cache/podsync/media.bin"
printf 'state log sentinel\n' > "$HOME/.local/state/podsync/logs/existing.log"
printf 'macOS config sentinel\n' > "$HOME/Library/Application Support/podsync/config.toml"
printf 'macOS cache sentinel\n' > "$HOME/Library/Caches/podsync/media.bin"
printf 'macOS log sentinel\n' > "$HOME/Library/Logs/podsync/existing.log"
printf 'bash startup sentinel\n' > "$HOME/.bashrc"
printf 'profile sentinel\n' > "$HOME/.profile"
printf 'zsh startup sentinel\n' > "$HOME/.zshrc"

cp "$DIST/$ARCHIVE" "$FAKE_RELEASE_DIR/$ARCHIVE"
cp "$DIST/checksums.txt" "$FAKE_RELEASE_DIR/checksums.txt"
cp "$DIST/install-podsync.sh" "$HOME/install-podsync.sh"
cp "$(dirname "$0")/fixtures/curl" "$(dirname "$0")/fixtures/uname" \
	"$(dirname "$0")/fixtures/sysctl" "$FAKE_BIN_DIR/"
chmod 755 "$FAKE_BIN_DIR/curl" "$FAKE_BIN_DIR/uname" "$FAKE_BIN_DIR/sysctl"

export HOME FAKE_OS FAKE_MACHINE
if [ "$TARGET" = darwin-arm64 ]; then FAKE_ARM64=1; else FAKE_ARM64=0; fi
export FAKE_ARM64
export FAKE_REAL_HOME="$HOME"
export FAKE_RELEASE_DIR
export FAKE_LATEST_URL="https://github.com/HansMontana/podsync/releases/tag/$TAG"
export FAKE_REDIRECT_HOST=release-assets.githubusercontent.com
export FAKE_CURL_LOG="$TEST_ROOT/curl.log"
export FAKE_CURL_OPTIONS_LOG="$TEST_ROOT/curl-options.log"
export FAKE_BLOCK_MARKER="$TEST_ROOT/download-blocked"
export FAKE_CONTINUE_FILE="$TEST_ROOT/continue-download"
export FAKE_HANG_MARKER="$TEST_ROOT/version-hung"
REAL_CP="$(command -v cp)"
REAL_SLEEP="$(command -v sleep)"
export REAL_CP REAL_SLEEP
export SHELL=/bin/bash
export PATH="$FAKE_BIN_DIR:$HOME/.local/bin:$PATH"

bash "$HOME/install-podsync.sh"
installed="$HOME/.local/bin/podsync"
[ -x "$installed" ] || { printf 'installed release binary is not executable\n' >&2; exit 1; }
[ ! -e "$installed.previous" ] || { printf 'fresh install created a rollback backup\n' >&2; exit 1; }
version_home="$HOME"
reported_version="$(
	HOME="$version_home" \
		XDG_CONFIG_HOME="$version_home/.config" \
		XDG_CACHE_HOME="$version_home/.cache" \
		XDG_STATE_HOME="$version_home/.local/state" \
		XDG_DATA_HOME="$version_home/.local/share" \
		TMPDIR="$TEST_ROOT" \
		"$installed" --version
)"
[ "$reported_version" = "podsync $TAG" ] || {
	printf 'installed release binary reported the wrong version\n' >&2
	exit 1
}
cp -p "$installed" "$TEST_ROOT/installed-first"

: > "$FAKE_CURL_LOG"
bash "$HOME/install-podsync.sh"
cmp "$TEST_ROOT/installed-first" "$installed"
[ ! -e "$installed.previous" ] || { printf 'no-op created a rollback backup\n' >&2; exit 1; }
[ "$(awk 'END { print NR }' "$FAKE_CURL_LOG")" = 1 ] || {
	printf 'up-to-date check downloaded assets unnecessarily\n' >&2
	exit 1
}

[ "$(cat "$HOME/.config/podsync/config.toml")" = 'config sentinel' ]
[ "$(cat "$HOME/.cache/podsync/media.bin")" = 'cache sentinel' ]
[ "$(cat "$HOME/.local/state/podsync/logs/existing.log")" = 'state log sentinel' ]
[ "$(cat "$HOME/Library/Application Support/podsync/config.toml")" = 'macOS config sentinel' ]
[ "$(cat "$HOME/Library/Caches/podsync/media.bin")" = 'macOS cache sentinel' ]
[ "$(cat "$HOME/Library/Logs/podsync/existing.log")" = 'macOS log sentinel' ]
[ "$(cat "$HOME/.bashrc")" = 'bash startup sentinel' ]
[ "$(cat "$HOME/.profile")" = 'profile sentinel' ]
[ "$(cat "$HOME/.zshrc")" = 'zsh startup sentinel' ]
printf 'Installer release smoke passed: %s (%s)\n' "$TAG" "$TARGET"
