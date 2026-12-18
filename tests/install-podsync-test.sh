#!/usr/bin/env bash
set -euo pipefail
LC_ALL=C
export LC_ALL

ROOT="$(cd -P "$(dirname "$0")/.." && pwd -P)"
UPDATER="$ROOT/scripts/install-podsync.sh"
FIXTURES="$ROOT/tests/fixtures"
ORIGINAL_PATH="$PATH"
REAL_CP="$(command -v cp)"
REAL_MV="$(command -v mv)"
REAL_MKDIR="$(command -v mkdir)"
REAL_SLEEP="$(command -v sleep)"
TEST_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/podsync-updater-tests.XXXXXX")"
CASE_NUMBER=0
TESTS_RUN=0

cleanup_tests() {
	rm -rf "$TEST_ROOT"
}
trap cleanup_tests EXIT

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

assert_contains() {
	case "$1" in
		*"$2"*) ;;
		*) fail "$3: missing text: $2; output: $1" ;;
	esac
}

assert_install_location() {
	local expected_directory
	expected_directory="$(cd -P "$BIN_DIR" 2>/dev/null && pwd -P)" || fail 'cannot resolve fixture installation directory'
	assert_contains "$UPDATE_OUTPUT" "Installed podsync $1 at $expected_directory/podsync" 'initial installation location'
}

assert_not_contains() {
	case "$1" in
		*"$2"*) fail "$3: unexpected text: $2" ;;
		*) ;;
	esac
}

assert_status() {
	[ "$UPDATE_STATUS" = "$1" ] || fail "$2: exit status $UPDATE_STATUS, expected $1; output: $UPDATE_OUTPUT"
}

assert_original() {
	local expected="$1"
	local actual
	actual="$("$BIN" --version 2>/dev/null)" || fail 'installed fixture executable stopped running'
	[ "$actual" = "podsync $expected" ] || fail "installed executable is $actual, expected podsync $expected"
}

assert_no_lock() {
	[ ! -e "$BIN_DIR/.podsync-updater.lock" ] || fail 'updater left its lock directory behind'
}

new_case() {
	CASE_NUMBER=$((CASE_NUMBER + 1))
	CASE_DIR="$TEST_ROOT/case-$CASE_NUMBER"
	HOME="$CASE_DIR/home"
	FAKE_REAL_HOME="$HOME"
	BIN_DIR="$HOME/.local/bin"
	BIN="$BIN_DIR/podsync"
	FAKE_BIN_DIR="$CASE_DIR/fake-bin"
	FAKE_RELEASE_DIR="$CASE_DIR/release"
	FAKE_CURL_LOG="$CASE_DIR/curl.log"
	FAKE_CURL_OPTIONS_LOG="$CASE_DIR/curl-options.log"
	FAKE_ID_LOG="$CASE_DIR/id.log"
	FAKE_LOCK_ATTEMPTS="$CASE_DIR/lock-attempts.log"
	FAKE_BLOCK_MARKER="$CASE_DIR/download-blocked"
	FAKE_CONTINUE_FILE="$CASE_DIR/continue-download"
	FAKE_MV_BLOCK_MARKER="$CASE_DIR/mv-blocked"
	FAKE_MV_CONTINUE_FILE="$CASE_DIR/continue-mv"
	FAKE_LATEST_URL='https://github.com/HansMontana/podsync/releases/tag/v0.4.0'
	FAKE_OS=Linux
	FAKE_MACHINE=x86_64
	FAKE_ARM64=0
	FAKE_REDIRECT_HOST=release-assets.githubusercontent.com
	FAKE_CURL_FAIL_URL=''
	FAKE_BLOCK_ARCHIVE=0
	FAKE_HANG_ENABLE=0
	FAKE_HANG_MARKER="$CASE_DIR/version-hung"
	FAKE_ASSERT_ISOLATED=0
	FAKE_MV_FAIL=''
	FAKE_MV_BLOCK=0
	FAKE_CP_FAIL=''
	FAKE_ID_UID=1000
	FAKE_TRACK_LOCK=0
	UPDATE_OUTPUT=''
	UPDATE_STATUS=0

	mkdir -p "$BIN_DIR" "$FAKE_BIN_DIR" "$HOME/.config/podsync" \
		"$HOME/.cache/podsync" "$HOME/.local/state/podsync/logs" "$CASE_DIR/device/Podsync"
	HOME="$(cd -P "$HOME" && pwd -P)"
	FAKE_REAL_HOME="$HOME"
	BIN_DIR="$HOME/.local/bin"
	BIN="$BIN_DIR/podsync"
	cp "$FIXTURES/curl" "$FAKE_BIN_DIR/curl"
	cp "$FIXTURES/id" "$FAKE_BIN_DIR/id"
	cp "$FIXTURES/mkdir" "$FAKE_BIN_DIR/mkdir"
	cp "$FIXTURES/uname" "$FAKE_BIN_DIR/uname"
	cp "$FIXTURES/sysctl" "$FAKE_BIN_DIR/sysctl"
	chmod 755 "$FAKE_BIN_DIR/curl" "$FAKE_BIN_DIR/id" "$FAKE_BIN_DIR/mkdir" "$FAKE_BIN_DIR/uname" "$FAKE_BIN_DIR/sysctl"
	export HOME FAKE_REAL_HOME BIN_DIR BIN FAKE_BIN_DIR FAKE_RELEASE_DIR FAKE_CURL_LOG
	export FAKE_CURL_OPTIONS_LOG FAKE_BLOCK_MARKER FAKE_CONTINUE_FILE
	export FAKE_ID_LOG FAKE_ID_UID
	export FAKE_LOCK_ATTEMPTS FAKE_TRACK_LOCK REAL_MKDIR
	export FAKE_MV_BLOCK_MARKER FAKE_MV_CONTINUE_FILE
	export FAKE_LATEST_URL FAKE_OS FAKE_MACHINE FAKE_ARM64 FAKE_REDIRECT_HOST
	export FAKE_CURL_FAIL_URL FAKE_BLOCK_ARCHIVE FAKE_HANG_ENABLE FAKE_HANG_MARKER
	export FAKE_ASSERT_ISOLATED
	export FAKE_MV_FAIL FAKE_MV_BLOCK FAKE_CP_FAIL
	export REAL_CP REAL_MV REAL_SLEEP
	export PATH="$FAKE_BIN_DIR:$BIN_DIR:$ORIGINAL_PATH"
	: > "$FAKE_CURL_LOG"
	: > "$FAKE_CURL_OPTIONS_LOG"
	: > "$FAKE_LOCK_ATTEMPTS"
	printf 'user configuration sentinel\n' > "$HOME/.config/podsync/config.toml"
	printf 'cached media sentinel\n' > "$HOME/.cache/podsync/media.bin"
	printf 'persistent log sentinel\n' > "$HOME/.local/state/podsync/logs/existing.log"
	printf 'device database sentinel\n' > "$CASE_DIR/device/Podsync/podsync.db"
	write_binary "$BIN" v0.3.1 ok
}

write_binary() {
	local path="$1"
	local version="$2"
	local behavior="$3"
	cat > "$path" <<EOF
#!/bin/sh
if [ "\${1:-}" = --hold ]; then
	: > "\${FIXTURE_HOLD_MARKER:-/dev/null}"
	/bin/sleep 1
	printf 'finished\\n'
	exit 0
fi
if [ "\${1:-}" = --version ]; then
	if [ "\${FAKE_ASSERT_ISOLATED:-0}" = 1 ]; then
		for directory in "\$HOME" "\$XDG_CONFIG_HOME" "\$XDG_CACHE_HOME" "\$XDG_STATE_HOME" "\$XDG_DATA_HOME" "\$TMPDIR"; do
			case "\$directory/" in
				"\${FAKE_REAL_HOME:-/nonexistent}/.config/"*|"\${FAKE_REAL_HOME:-/nonexistent}/.cache/"*|"\${FAKE_REAL_HOME:-/nonexistent}/.local/state/"*|"\${FAKE_REAL_HOME:-/nonexistent}/Library/Application Support/"*|"\${FAKE_REAL_HOME:-/nonexistent}/Library/Caches/"*|"\${FAKE_REAL_HOME:-/nonexistent}/Library/Logs/"*) exit 12 ;;
			esac
			mkdir -p "\$directory"
			: > "\$directory/updater-isolation-marker"
		done
	fi
	case "$behavior" in
		fail) exit 7 ;;
		extra) printf 'podsync $version\\nextra output\\n'; exit 0 ;;
		hang)
			if [ "\${FAKE_HANG_ENABLE:-0}" = 1 ]; then
				: > "\${FAKE_HANG_MARKER:-/dev/null}"
				exec /bin/sleep 60
			fi
			printf '%s\\n' 'podsync $version'
			exit 0
			;;
		*) printf 'podsync $version\\n'; exit 0 ;;
	esac
fi
exit 0
EOF
	chmod 755 "$path"
}

make_checksums() {
	(
		cd "$FAKE_RELEASE_DIR" || exit 1
		if command -v sha256sum >/dev/null 2>&1; then
			sha256sum podsync_*.tar.gz > checksums.txt
		else
			shasum -a 256 podsync_*.tar.gz > checksums.txt
		fi
	)
}

build_release() {
	local tag="$1"
	local archive_version="$2"
	local behavior="${3:-ok}"
	local archive_mode="${4:-normal}"
	local version="${tag#v}"
	local source="$CASE_DIR/release-source"
	local target archive

	rm -rf "$FAKE_RELEASE_DIR" "$source"
	mkdir -p "$FAKE_RELEASE_DIR" "$source"
	write_binary "$source/podsync" "$archive_version" "$behavior"
	printf 'host template fixture\n' > "$source/host.template.toml"
	printf 'device template fixture\n' > "$source/device.template.toml"
	printf 'license fixture\n' > "$source/LICENSE"
	case "$archive_mode" in
		extra)
			printf 'unexpected fixture\n' > "$source/unexpected"
			;;
		symlink)
			rm -f "$source/podsync"
			ln -s LICENSE "$source/podsync"
			;;
		hardlink)
			rm -f "$source/podsync"
			ln "$source/LICENSE" "$source/podsync"
			;;
		normal) ;;
		*) fail "unknown archive fixture mode: $archive_mode" ;;
	esac

	for target in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
		archive="podsync_${version}_${target}.tar.gz"
		if [ "$archive_mode" = extra ]; then
			tar -C "$source" -czf "$FAKE_RELEASE_DIR/$archive" \
				podsync host.template.toml device.template.toml LICENSE unexpected
		else
			tar -C "$source" -czf "$FAKE_RELEASE_DIR/$archive" \
				podsync host.template.toml device.template.toml LICENSE
		fi
	done
	make_checksums
	FAKE_LATEST_URL="https://github.com/HansMontana/podsync/releases/tag/$tag"
	export FAKE_LATEST_URL
}

run_updater() {
	set +e
	UPDATE_OUTPUT="$(/bin/bash "$UPDATER" 2>&1)"
	UPDATE_STATUS=$?
	set -e
}

prepare_install_case() {
	new_case
	rm -rf "$BIN_DIR"
	[ ! -e "$BIN_DIR" ] || fail 'fresh-install fixture retained its bin directory'
	PATH="$FAKE_BIN_DIR:$ORIGINAL_PATH"
	SHELL=/bin/bash
	export PATH SHELL
	printf 'bash startup sentinel\n' > "$HOME/.bashrc"
	printf 'profile sentinel\n' > "$HOME/.profile"
	printf 'zsh startup sentinel\n' > "$HOME/.zshrc"
}

assert_sentinels() {
	[ "$(cat "$HOME/.config/podsync/config.toml")" = 'user configuration sentinel' ] || fail 'host configuration changed'
	[ "$(cat "$HOME/.cache/podsync/media.bin")" = 'cached media sentinel' ] || fail 'host cache changed'
	[ "$(cat "$HOME/.local/state/podsync/logs/existing.log")" = 'persistent log sentinel' ] || fail 'persistent logs changed'
	[ "$(cat "$CASE_DIR/device/Podsync/podsync.db")" = 'device database sentinel' ] || fail 'device database changed'
}

pass() {
	TESTS_RUN=$((TESTS_RUN + 1))
	printf 'ok %s - %s\n' "$TESTS_RUN" "$1"
}

test_successful_upgrade_and_state_preservation() {
	new_case
	build_release v0.4.0 v0.4.0
	run_updater
	assert_status 0 'successful upgrade'
	assert_contains "$UPDATE_OUTPUT" 'Updated podsync from v0.3.1 to v0.4.0' 'successful upgrade'
	assert_original v0.4.0
	[ "$("$BIN.previous" --version)" = 'podsync v0.3.1' ] || fail 'previous executable backup is incorrect'
	assert_sentinels
	assert_no_lock
	pass 'upgrade verifies and atomically installs latest release while preserving state'
}

test_noop_does_not_download_archive_or_backup() {
	new_case
	write_binary "$BIN" v0.10.0 ok
	build_release v0.10.0 v0.10.0
	run_updater
	assert_status 0 'up-to-date no-op'
	assert_contains "$UPDATE_OUTPUT" 'No changes required.' 'up-to-date no-op'
	[ "$(awk 'END { print NR }' "$FAKE_CURL_LOG")" = 1 ] || fail 'no-op downloaded checksums or archive'
	[ ! -e "$BIN.previous" ] || fail 'no-op created a backup'
	assert_sentinels
	pass 'up-to-date run performs no archive download or replacement'
}

test_numeric_version_comparison_and_downgrade_refusal() {
	new_case
	write_binary "$BIN" v0.9.9 ok
	build_release v0.10.0 v0.10.0
	run_updater
	assert_status 0 'numeric version upgrade'
	assert_original v0.10.0

	new_case
	write_binary "$BIN" v1.10.0 ok
	build_release v1.9.9 v1.9.9
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'newer installed version was downgraded'
	assert_contains "$UPDATE_OUTPUT" 'refusing to downgrade' 'downgrade refusal'
	[ "$(awk 'END { print NR }' "$FAKE_CURL_LOG")" = 1 ] || fail 'downgrade downloaded release assets'
	assert_original v1.10.0
	[ ! -e "$BIN.previous" ] || fail 'downgrade created a backup'
	pass 'numeric comparison handles multi-digit components and refuses downgrade'
}

test_unknown_and_development_versions_are_refused() {
	new_case
	write_binary "$BIN" dev ok
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'development build was replaced'
	assert_contains "$UPDATE_OUTPUT" 'development build' 'development build refusal'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'development build refusal accessed the network'
	[ ! -e "$BIN.previous" ] || fail 'development build refusal created a backup'

	new_case
	write_binary "$BIN" v0.3.1 extra
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'unrecognized version output was accepted'
	assert_contains "$UPDATE_OUTPUT" 'unknown version format' 'unknown version refusal'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'unknown version refusal accessed the network'

	new_case
	write_binary "$BIN" v01.2.3 ok
	build_release v1.2.4 v1.2.4
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'leading-zero version was accepted'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'malformed installed version accessed the network'
	pass 'development and unrecognized installed versions are refused before network access'
}

test_platform_target_selection() {
	local os machine arm target asset
	for combination in 'Linux x86_64 0 linux-amd64' 'Linux aarch64 0 linux-arm64' \
		'Darwin x86_64 0 darwin-amd64' 'Darwin arm64 1 darwin-arm64' \
		'Darwin x86_64 1 darwin-arm64'; do
		IFS=' ' read -r os machine arm target <<< "$combination"
		new_case
		FAKE_OS="$os" FAKE_MACHINE="$machine" FAKE_ARM64="$arm"
		export FAKE_OS FAKE_MACHINE FAKE_ARM64
		build_release v0.4.0 v0.4.0
		run_updater
		assert_status 0 "platform $target"
		asset="podsync_0.4.0_${target}.tar.gz"
		assert_contains "$(cat "$FAKE_CURL_LOG")" "$asset" "platform $target"
		assert_original v0.4.0
	done
	pass 'Linux amd64/arm64, macOS Intel/Apple Silicon, and Rosetta target selection'
}

test_unsupported_platforms_fail_before_network() {
	new_case
	FAKE_OS=FreeBSD
	export FAKE_OS
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'unsupported OS was accepted'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'unsupported OS accessed the network'
	assert_original v0.3.1

	new_case
	FAKE_MACHINE=armv7l
	export FAKE_MACHINE
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'unsupported architecture was accepted'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'unsupported architecture accessed the network'
	assert_original v0.3.1
	pass 'unsupported OS and architecture are rejected before downloads'
}

test_root_refusal_precedes_network_lock_and_destination_changes() {
	new_case
	FAKE_ID_UID=0
	FAKE_TRACK_LOCK=1
	export FAKE_ID_UID
	export FAKE_TRACK_LOCK
	build_release v0.4.0 v0.4.0
	write_binary "$BIN" v0.3.1 ok
	cp -p "$BIN" "$CASE_DIR/original-podsync"
	"$REAL_MKDIR" "$CASE_DIR/probe"
	"$FAKE_BIN_DIR/mkdir" "$CASE_DIR/probe/.podsync-updater.lock"
	[ "$(cat "$FAKE_LOCK_ATTEMPTS")" = "$CASE_DIR/probe/.podsync-updater.lock" ] || fail 'mkdir instrumentation missed a lock creation attempt'
	rm -rf "$CASE_DIR/probe/.podsync-updater.lock"
	: > "$FAKE_LOCK_ATTEMPTS"
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'root execution was accepted'
	assert_contains "$UPDATE_OUTPUT" 'do not run this installer as root' 'root refusal'
	[ "$(cat "$FAKE_ID_LOG")" = 0 ] || fail 'installer did not use controlled root identity result'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'root refusal accessed the network'
	[ ! -s "$FAKE_LOCK_ATTEMPTS" ] || fail 'root refusal attempted updater lock creation'
	assert_no_lock
	cmp -s "$CASE_DIR/original-podsync" "$BIN" || fail 'root refusal changed the installation destination'
	[ ! -e "$BIN.previous" ] || fail 'root refusal changed the rollback destination'
	assert_sentinels

	new_case
	FAKE_ID_UID=0
	FAKE_TRACK_LOCK=1
	export FAKE_ID_UID FAKE_TRACK_LOCK
	rm -rf "$HOME/.local"
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'fresh install accepted root execution'
	assert_contains "$UPDATE_OUTPUT" 'do not run this installer as root' 'fresh install root refusal'
	[ "$(cat "$FAKE_ID_LOG")" = 0 ] || fail 'fresh installer did not use controlled root identity result'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'fresh install root refusal accessed the network'
	[ ! -s "$FAKE_LOCK_ATTEMPTS" ] || fail 'fresh install root refusal attempted updater lock creation'
	assert_no_lock
	[ ! -e "$HOME/.local" ] || fail 'root refusal created the installation directory'
	[ "$(cat "$HOME/.config/podsync/config.toml")" = 'user configuration sentinel' ] || fail 'fresh root refusal changed host configuration'
	[ "$(cat "$HOME/.cache/podsync/media.bin")" = 'cached media sentinel' ] || fail 'fresh root refusal changed host cache'
	[ "$(cat "$CASE_DIR/device/Podsync/podsync.db")" = 'device database sentinel' ] || fail 'fresh root refusal changed device database'
	pass 'root execution is refused before network, lock, or installation-destination changes'
}

test_installation_preflight() {
	new_case
	rm -f "$BIN"
	build_release v0.4.0 v0.4.0
	run_updater
	assert_status 0 'initial installation in an existing bin directory'
	assert_install_location v0.4.0
	[ -x "$BIN" ] || fail 'initial installation did not create an executable'
	[ ! -e "$BIN.previous" ] || fail 'initial installation created an unnecessary backup'
	assert_sentinels

	new_case
	mv "$BIN" "$CASE_DIR/real-podsync"
	ln -s "$CASE_DIR/real-podsync" "$BIN"
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'symlinked executable was accepted'
	[ -L "$BIN" ] || fail 'symlink was replaced'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'symlink refusal accessed the network'

	new_case
	ln -s "$CASE_DIR/missing-backup-target" "$BIN.previous"
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'symlinked rollback file was accepted'
	[ -L "$BIN.previous" ] || fail 'symlinked rollback file was replaced'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'rollback-path refusal accessed the network'
	assert_original v0.3.1

	new_case
	mv "$BIN_DIR" "$CASE_DIR/real-bin"
	ln -s "$CASE_DIR/real-bin" "$BIN_DIR"
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'symlinked installation directory was accepted'
	[ -L "$BIN_DIR" ] || fail 'symlinked installation directory was replaced'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'symlinked directory refusal accessed the network'

	new_case
	chmod 555 "$BIN_DIR"
	build_release v0.4.0 v0.4.0
	run_updater
	chmod 755 "$BIN_DIR"
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'unwritable directory was accepted'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'unwritable directory accessed the network'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0
	mkdir "$CASE_DIR/other-bin"
	write_binary "$CASE_DIR/other-bin/podsync" v0.2.0 ok
	PATH="$FAKE_BIN_DIR:$CASE_DIR/other-bin:$BIN_DIR:$ORIGINAL_PATH"
	export PATH
	run_updater
	assert_status 0 'PATH precedence warning'
	assert_contains "$UPDATE_OUTPUT" 'PATH resolves podsync to' 'PATH precedence warning'
	[ "$("$CASE_DIR/other-bin/podsync" --version)" = 'podsync v0.2.0' ] || fail 'PATH-preferred executable was modified'
	assert_original v0.4.0
	pass 'missing, symlinked, and unwritable installations fail safely'
}

test_initial_installation_and_upgrade_lifecycle() {
	prepare_install_case
	build_release v0.4.0 v0.4.0
	run_updater
	assert_status 0 'fresh installation without ~/.local/bin'
	assert_install_location v0.4.0
	assert_contains "$UPDATE_OUTPUT" 'export PATH=' 'PATH guidance'
	# shellcheck disable=SC2088
	assert_contains "$UPDATE_OUTPUT" '~/.bashrc' 'Bash PATH guidance'
	assert_contains "$UPDATE_OUTPUT" 'device.template.toml' 'device template guidance'
	assert_contains "$UPDATE_OUTPUT" 'FFmpeg and ffprobe are optional' 'runtime dependency guidance'
	[ -d "$BIN_DIR" ] || fail 'installer did not create ~/.local/bin'
	[ -x "$BIN" ] || fail 'fresh installation is not executable'
	assert_original v0.4.0
	[ ! -e "$BIN.previous" ] || fail 'fresh installation created an unnecessary rollback backup'
	assert_sentinels
	[ "$(cat "$HOME/.bashrc")" = 'bash startup sentinel' ] || fail 'installer changed .bashrc'
	[ "$(cat "$HOME/.profile")" = 'profile sentinel' ] || fail 'installer changed .profile'
	[ "$(cat "$HOME/.zshrc")" = 'zsh startup sentinel' ] || fail 'installer changed .zshrc'
	installed_copy="$CASE_DIR/installed-copy"
	cp -p "$BIN" "$installed_copy"
	: > "$FAKE_CURL_LOG"
	run_updater
	assert_status 0 'repeat installation when current'
	assert_contains "$UPDATE_OUTPUT" 'No changes required.' 'repeat installation when current'
	[ "$(awk 'END { print NR }' "$FAKE_CURL_LOG")" = 1 ] || fail 'current installation downloaded release assets'
	cmp -s "$installed_copy" "$BIN" || fail 'no-op changed the installed executable'
	[ ! -e "$BIN.previous" ] || fail 'no-op created a rollback backup'

	build_release v0.5.0 v0.5.0
	run_updater
	assert_status 0 'upgrade after initial installation'
	assert_original v0.5.0
	[ "$("$BIN.previous" --version)" = 'podsync v0.4.0' ] || fail 'upgrade did not retain the first installed version for rollback'
	assert_sentinels
	pass 'fresh install, no-op rerun, subsequent upgrade, PATH guidance, and state preservation'

	prepare_install_case
	SHELL=/bin/zsh
	export SHELL
	build_release v0.4.0 v0.4.0
	run_updater
	assert_status 0 'Zsh first-install guidance'
	# shellcheck disable=SC2088
	assert_contains "$UPDATE_OUTPUT" '~/.zshrc' 'Zsh PATH guidance'
	[ "$(cat "$HOME/.zshrc")" = 'zsh startup sentinel' ] || fail 'installer changed .zshrc'
	pass 'Zsh receives shell-specific PATH guidance without startup-file edits'
}

test_initial_install_creates_local_directory() {
	prepare_install_case
	mv "$HOME/.local/state/podsync/logs/existing.log" "$CASE_DIR/existing-log-sentinel"
	rm -rf "$HOME/.local"
	build_release v0.4.0 v0.4.0
	run_updater
	assert_status 0 'fresh install with no ~/.local directory'
	[ -d "$HOME/.local/bin" ] || fail 'installer did not create ~/.local/bin from scratch'
	assert_original v0.4.0
	[ "$(cat "$CASE_DIR/existing-log-sentinel")" = 'persistent log sentinel' ] || fail 'installer changed an existing host log'
	[ "$(cat "$HOME/.config/podsync/config.toml")" = 'user configuration sentinel' ] || fail 'installer changed host configuration'
	[ "$(cat "$HOME/.cache/podsync/media.bin")" = 'cached media sentinel' ] || fail 'installer changed host cache'
	pass 'installer creates both ~/.local and ~/.local/bin when absent'
}

test_initial_installation_rejections_and_failures() {
	prepare_install_case
	FAKE_OS=FreeBSD
	export FAKE_OS
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'unsupported platform was installed'
	[ ! -e "$BIN" ] || fail 'unsupported platform left an executable'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'unsupported platform accessed the network'

	prepare_install_case
	build_release v0.4.0 v0.4.0
	FAKE_CURL_FAIL_URL='https://github.com/HansMontana/podsync/releases/latest'
	export FAKE_CURL_FAIL_URL
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'release-discovery failure was ignored on fresh install'
	[ ! -e "$BIN" ] || fail 'release-discovery failure left an executable'
	assert_no_lock

	prepare_install_case
	build_release v0.4.0 v0.4.0
	FAKE_CURL_FAIL_URL='https://github.com/HansMontana/podsync/releases/download/v0.4.0/podsync_0.4.0_linux-amd64.tar.gz'
	export FAKE_CURL_FAIL_URL
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'archive download failure was ignored on fresh install'
	[ ! -e "$BIN" ] || fail 'archive download failure left an executable'
	assert_no_lock

	prepare_install_case
	build_release v0.4.0 v0.4.0
	printf 'corrupt' >> "$FAKE_RELEASE_DIR/podsync_0.4.0_linux-amd64.tar.gz"
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'checksum mismatch was accepted on fresh install'
	[ ! -e "$BIN" ] || fail 'checksum mismatch left an executable'
	assert_no_lock

	prepare_install_case
	build_release v0.4.0 v0.4.0 extra extra
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'invalid archive contents were accepted on fresh install'
	[ ! -e "$BIN" ] || fail 'invalid archive left an executable'
	assert_no_lock

	prepare_install_case
	build_release v0.4.0 v0.4.1
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'incorrect executable version was installed'
	[ ! -e "$BIN" ] || fail 'incorrect executable version left a destination file'
	assert_no_lock

	prepare_install_case
	build_release v0.4.0 v0.4.0 fail
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'downloaded executable that fails --version was installed'
	[ ! -e "$BIN" ] || fail 'failed executable check left a destination file'
	assert_no_lock
	assert_sentinels
	pass 'unsupported targets and failed discovery/download/verification never leave an executable'
}

test_initial_installation_destination_safety() {
	prepare_install_case
	mv "$HOME/.local" "$CASE_DIR/real-local"
	ln -s "$CASE_DIR/real-local" "$HOME/.local"
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'fresh install accepted a symlinked ~/.local directory'
	[ -L "$HOME/.local" ] || fail 'fresh install replaced a symlinked ~/.local directory'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'symlinked ~/.local rejection accessed the network'

	prepare_install_case
	mkdir -p "$BIN_DIR"
	ln -s "$CASE_DIR/not-podsync" "$BIN"
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'fresh install replaced a destination symlink'
	[ -L "$BIN" ] || fail 'fresh install removed a destination symlink'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'destination symlink rejection accessed the network'

	prepare_install_case
	mkdir -p "$BIN_DIR"
	mkdir "$BIN"
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'fresh install replaced an invalid directory destination'
	[ -d "$BIN" ] || fail 'invalid destination directory was replaced'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'invalid destination rejection accessed the network'

	prepare_install_case
	mkdir -p "$BIN_DIR"
	printf 'not executable\n' > "$BIN"
	build_release v0.4.0 v0.4.0
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'fresh install replaced a non-executable regular file'
	[ "$(cat "$BIN")" = 'not executable' ] || fail 'invalid destination file was replaced'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'invalid file rejection accessed the network'

	prepare_install_case
	mkdir -p "$BIN_DIR"
	chmod 555 "$BIN_DIR"
	build_release v0.4.0 v0.4.0
	run_updater
	chmod 755 "$BIN_DIR"
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'fresh install accepted a non-writable destination directory'
	[ ! -e "$BIN" ] || fail 'permission failure left an executable'
	[ ! -s "$FAKE_CURL_LOG" ] || fail 'permission failure accessed the network'
	pass 'fresh install refuses symbolic links, invalid destinations, and unwritable directories'
}

test_initial_installation_interrupt_and_concurrency() {
	prepare_install_case
	build_release v0.4.0 v0.4.0
	FAKE_BLOCK_ARCHIVE=1
	export FAKE_BLOCK_ARCHIVE
	/bin/bash "$UPDATER" > "$CASE_DIR/interrupted-install.out" 2>&1 &
	installer_pid=$!
	tries=0
	while [ ! -e "$FAKE_BLOCK_MARKER" ] && [ "$tries" -lt 200 ]; do
		"$REAL_SLEEP" 0.05
		tries=$((tries + 1))
	done
	[ -e "$FAKE_BLOCK_MARKER" ] || fail 'fresh installer did not reach blocked download fixture'
	[ "$(cat "$BIN_DIR/.podsync-updater.lock/mode")" = install ] || fail 'initial installation lock did not record its recovery mode'
	kill -TERM "$installer_pid"
	: > "$FAKE_CONTINUE_FILE"
	if wait "$installer_pid"; then fail 'interrupted fresh installation reported success'; fi
	[ ! -e "$BIN" ] || fail 'interrupted download left an executable'
	[ ! -e "$BIN.previous" ] || fail 'interrupted fresh installation created a backup'
	assert_no_lock
	assert_sentinels

	prepare_install_case
	build_release v0.4.0 v0.4.0
	FAKE_BLOCK_ARCHIVE=1
	export FAKE_BLOCK_ARCHIVE
	/bin/bash "$UPDATER" > "$CASE_DIR/destination-race-install.out" 2>&1 &
	installer_pid=$!
	tries=0
	while [ ! -e "$FAKE_BLOCK_MARKER" ] && [ "$tries" -lt 200 ]; do
		"$REAL_SLEEP" 0.05
		tries=$((tries + 1))
	done
	[ -e "$FAKE_BLOCK_MARKER" ] || fail 'fresh installer did not reach destination-race fixture'
	write_binary "$BIN" v0.2.0 ok
	: > "$FAKE_CONTINUE_FILE"
	if wait "$installer_pid"; then fail 'fresh installer replaced a concurrently created executable'; fi
	assert_original v0.2.0
	[ ! -e "$BIN.previous" ] || fail 'destination race created a rollback backup'
	assert_no_lock

	prepare_install_case
	build_release v0.4.0 v0.4.0
	FAKE_MV_BLOCK=1
	export FAKE_MV_BLOCK
	install_failure_command_wrappers
	/bin/bash "$UPDATER" > "$CASE_DIR/interrupted-stage.out" 2>&1 &
	installer_pid=$!
	tries=0
	while [ ! -e "$FAKE_MV_BLOCK_MARKER" ] && [ "$tries" -lt 400 ]; do
		"$REAL_SLEEP" 0.05
		tries=$((tries + 1))
	done
	[ -e "$FAKE_MV_BLOCK_MARKER" ] || fail 'fresh installer did not reach the atomic replacement fixture'
	kill -TERM "$installer_pid"
	: > "$FAKE_MV_CONTINUE_FILE"
	if wait "$installer_pid"; then fail 'interrupted atomic first install reported success'; fi
	[ ! -e "$BIN" ] || fail 'interrupted atomic first install left its executable behind'
	[ ! -e "$BIN.previous" ] || fail 'interrupted atomic first install created a backup'
	assert_no_lock
	assert_sentinels

	prepare_install_case
	build_release v0.4.0 v0.4.0
	FAKE_BLOCK_ARCHIVE=1
	export FAKE_BLOCK_ARCHIVE
	/bin/bash "$UPDATER" > "$CASE_DIR/concurrent-install.out" 2>&1 &
	first_pid=$!
	tries=0
	while [ ! -e "$FAKE_BLOCK_MARKER" ] && [ "$tries" -lt 200 ]; do
		"$REAL_SLEEP" 0.05
		tries=$((tries + 1))
	done
	[ -e "$FAKE_BLOCK_MARKER" ] || fail 'first fresh installer did not reach blocked download fixture'
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'concurrent fresh installer was not rejected'
	assert_contains "$UPDATE_OUTPUT" 'lock exists' 'concurrent fresh installer refusal'
	: > "$FAKE_CONTINUE_FILE"
	if wait "$first_pid"; then first_status=0; else first_status=$?; fi
	[ "$first_status" = 0 ] || fail "first fresh installation failed: $(cat "$CASE_DIR/concurrent-install.out")"
	assert_original v0.4.0
	[ ! -e "$BIN.previous" ] || fail 'concurrent fresh install created an unnecessary backup'
	assert_no_lock
	assert_sentinels
	pass 'handled interruption cleans fresh installs and the directory-local lock serializes first installs'
}

test_release_lookup_and_network_failures() {
	new_case
	build_release v0.4.0 v0.4.0
	FAKE_LATEST_URL='https://example.invalid/releases/tag/v0.4.0'
	export FAKE_LATEST_URL
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'foreign release URL was accepted'
	[ "$(awk 'END { print NR }' "$FAKE_CURL_LOG")" = 1 ] || fail 'foreign URL downloaded assets'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0
	FAKE_LATEST_URL='https://github.com/HansMontana/podsync/releases/tag/v0.4.0-rc.1'
	export FAKE_LATEST_URL
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'prerelease tag was accepted'
	[ "$(awk 'END { print NR }' "$FAKE_CURL_LOG")" = 1 ] || fail 'prerelease downloaded assets'

	new_case
	build_release v0.4.0 v0.4.0
	FAKE_CURL_FAIL_URL='https://github.com/HansMontana/podsync/releases/latest'
	export FAKE_CURL_FAIL_URL
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'release lookup failure was ignored'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0
	FAKE_CURL_FAIL_URL='https://github.com/HansMontana/podsync/releases/download/v0.4.0/podsync_0.4.0_linux-amd64.tar.gz'
	export FAKE_CURL_FAIL_URL
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'archive network failure was ignored'
	assert_original v0.3.1
	[ ! -e "$BIN.previous" ] || fail 'network failure created a backup'
	pass 'release lookup, unexpected tag, prerelease, and download failures are bounded and non-destructive'
}

test_redirects_and_checksum_failures() {
	new_case
	build_release v0.4.0 v0.4.0
	FAKE_REDIRECT_HOST=downloads.example.invalid
	export FAKE_REDIRECT_HOST
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'untrusted redirect host was accepted'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0
	printf 'malformed checksum entry\n' > "$FAKE_RELEASE_DIR/checksums.txt"
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'malformed checksum was accepted'
	[ "$(awk '/\.tar\.gz/ { count++ } END { print count + 0 }' "$FAKE_CURL_LOG")" = 0 ] || fail 'archive downloaded before checksum entry validation'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0
	awk '$2 != "podsync_0.4.0_linux-amd64.tar.gz"' \
		"$FAKE_RELEASE_DIR/checksums.txt" > "$CASE_DIR/checksums.missing"
	mv "$CASE_DIR/checksums.missing" "$FAKE_RELEASE_DIR/checksums.txt"
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'missing checksum entry was accepted'
	[ "$(awk '/\.tar\.gz/ { count++ } END { print count + 0 }' "$FAKE_CURL_LOG")" = 0 ] || fail 'archive downloaded without a checksum entry'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0
	awk '$2 != "podsync_0.4.0_linux-amd64.tar.gz"' \
		"$FAKE_RELEASE_DIR/checksums.txt" > "$CASE_DIR/checksums.missing"
	mv "$CASE_DIR/checksums.missing" "$FAKE_RELEASE_DIR/checksums.txt"
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'missing checksum entry was accepted'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0
	archive='podsync_0.4.0_linux-amd64.tar.gz'
	awk -v name="$archive" '{ print; if ($2 == name) print }' \
		"$FAKE_RELEASE_DIR/checksums.txt" > "$CASE_DIR/checksums.duplicate"
	mv "$CASE_DIR/checksums.duplicate" "$FAKE_RELEASE_DIR/checksums.txt"
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'duplicate checksum entry was accepted'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0
	printf 'corrupt' >> "$FAKE_RELEASE_DIR/podsync_0.4.0_linux-amd64.tar.gz"
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'checksum mismatch was accepted'
	assert_contains "$UPDATE_OUTPUT" 'checksum verification failed' 'checksum mismatch'
	assert_original v0.3.1
	pass 'redirects and malformed, duplicate, or mismatched checksums are rejected'
}

test_archive_safety_and_executable_validation() {
	local mode
	for mode in extra symlink hardlink; do
		new_case
		build_release v0.4.0 v0.4.0 ok "$mode"
		run_updater
		[ "$UPDATE_STATUS" -ne 0 ] || fail "$mode archive was accepted"
		assert_original v0.3.1
		[ ! -e "$BIN.previous" ] || fail "$mode archive created a backup"
	done

	new_case
	build_release v0.4.0 v0.4.1
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'wrong executable version was accepted'
	assert_contains "$UPDATE_OUTPUT" 'expected v0.4.0' 'wrong executable version'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0 fail
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'non-running executable was accepted'
	assert_original v0.3.1

	new_case
	build_release v0.4.0 v0.4.0
	printf 'not a tar archive' > "$FAKE_RELEASE_DIR/podsync_0.4.0_linux-amd64.tar.gz"
	make_checksums
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'invalid archive was accepted'
	assert_original v0.3.1
	pass 'unexpected archive members, links, bad executable versions, and invalid executables are rejected'
}

test_version_check_timeout_and_isolation() {
	new_case
	write_binary "$BIN" v0.3.1 hang
	FAKE_HANG_ENABLE=1
	FAKE_ASSERT_ISOLATED=1
	FAKE_HANG_MARKER="$CASE_DIR/installed-hung"
	export FAKE_HANG_ENABLE FAKE_ASSERT_ISOLATED FAKE_HANG_MARKER
	build_release v0.4.0 v0.4.0
	run_updater
	FAKE_HANG_ENABLE=0
	FAKE_ASSERT_ISOLATED=0
	export FAKE_HANG_ENABLE
	export FAKE_ASSERT_ISOLATED
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'hung installed version check was accepted'
	assert_contains "$UPDATE_OUTPUT" 'did not finish --version' 'installed version timeout'
	assert_original v0.3.1
	assert_no_lock

	new_case
	build_release v0.4.0 v0.4.0 hang
	FAKE_HANG_ENABLE=1
	FAKE_ASSERT_ISOLATED=1
	FAKE_HANG_MARKER="$CASE_DIR/downloaded-hung"
	export FAKE_HANG_ENABLE FAKE_ASSERT_ISOLATED FAKE_HANG_MARKER
	run_updater
	FAKE_HANG_ENABLE=0
	FAKE_ASSERT_ISOLATED=0
	export FAKE_HANG_ENABLE
	export FAKE_ASSERT_ISOLATED
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'hung downloaded version check was accepted'
	assert_contains "$UPDATE_OUTPUT" 'did not finish --version' 'downloaded version timeout'
	assert_original v0.3.1
	[ ! -e "$BIN.previous" ] || fail 'timed out verification created a backup'
	assert_no_lock
	assert_sentinels
	pass 'version checks time out and isolated HOME/XDG directories preserve user state'
}

install_failure_command_wrappers() {
	cat > "$FAKE_BIN_DIR/cp" <<'EOF'
#!/bin/sh
last=''
for arg do last="$arg"; done
case "${FAKE_CP_FAIL:-}:$last" in
	backup:*podsync.previous.new) exit 1 ;;
esac
exec "$REAL_CP" "$@"
EOF
	cat > "$FAKE_BIN_DIR/mv" <<'EOF'
#!/bin/sh
previous=''
last=''
for arg do previous="$last"; last="$arg"; done
if [ "${FAKE_MV_BLOCK:-0}" = 1 ] &&
	[ "$(basename "$previous")" = podsync.new ] && [ "$(basename "$last")" = podsync ]; then
	: > "$FAKE_MV_BLOCK_MARKER"
	while [ ! -e "$FAKE_MV_CONTINUE_FILE" ]; do "$REAL_SLEEP" 0.05; done
fi
case "${FAKE_MV_FAIL:-}:$(basename "$previous"):$(basename "$last")" in
	replace:podsync.new:podsync) exit 1 ;;
	backup:podsync.previous.new:podsync.previous) exit 1 ;;
esac
exec "$REAL_MV" "$@"
EOF
	chmod 755 "$FAKE_BIN_DIR/cp" "$FAKE_BIN_DIR/mv"
}

test_backup_replacement_failures_and_bounded_rollback() {
	new_case
	build_release v0.4.0 v0.4.0
	printf 'older backup\n' > "$BIN.previous"
	FAKE_CP_FAIL=backup
	export FAKE_CP_FAIL
	install_failure_command_wrappers
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'backup creation failure was ignored'
	assert_original v0.3.1
	[ "$(cat "$BIN.previous")" = 'older backup' ] || fail 'failed backup creation replaced the existing rollback file'
	assert_no_lock

	new_case
	build_release v0.4.0 v0.4.0
	printf 'older backup\n' > "$BIN.previous"
	FAKE_MV_FAIL=replace
	export FAKE_MV_FAIL
	install_failure_command_wrappers
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'replacement failure was ignored'
	assert_original v0.3.1
	[ "$(cat "$BIN.previous")" = 'older backup' ] || fail 'failed replacement changed existing rollback file'
	assert_no_lock

	new_case
	build_release v0.4.0 v0.4.0
	printf 'older backup\n' > "$BIN.previous"
	FAKE_MV_FAIL=backup
	export FAKE_MV_FAIL
	install_failure_command_wrappers
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'backup promotion failure was ignored'
	assert_original v0.3.1
	[ "$(cat "$BIN.previous")" = 'older backup' ] || fail 'failed backup promotion changed previous backup'
	assert_no_lock

	new_case
	build_release v0.4.0 v0.4.0
	run_updater
	assert_status 0 'first bounded-backup upgrade'
	build_release v0.5.0 v0.5.0
	run_updater
	assert_status 0 'second bounded-backup upgrade'
	assert_original v0.5.0
	[ "$("$BIN.previous" --version)" = 'podsync v0.4.0' ] || fail 'backup is not the immediately preceding executable'
	backup_count=0
	for backup_path in "$BIN_DIR"/podsync.previous*; do
		[ -e "$backup_path" ] || continue
		backup_count=$((backup_count + 1))
	done
	[ "$backup_count" = 1 ] || fail 'backup retention is not bounded to one prior executable'
	pass 'backup creation, replacement rollback, backup preservation, and bounded retention'
}

test_destination_race_and_running_process() {
	new_case
	build_release v0.4.0 v0.4.0
	FAKE_BLOCK_ARCHIVE=1
	export FAKE_BLOCK_ARCHIVE
	/bin/bash "$UPDATER" > "$CASE_DIR/race.out" 2>&1 &
	updater_pid=$!
	tries=0
	while [ ! -e "$FAKE_BLOCK_MARKER" ] && [ "$tries" -lt 200 ]; do
		"$REAL_SLEEP" 0.05
		tries=$((tries + 1))
	done
	[ -e "$FAKE_BLOCK_MARKER" ] || fail 'updater did not reach race fixture'
	write_binary "$CASE_DIR/external-podsync" v0.3.2 ok
	mv -f "$CASE_DIR/external-podsync" "$BIN"
	: > "$FAKE_CONTINUE_FILE"
	if wait "$updater_pid"; then fail 'updater overwrote a concurrently changed executable'; fi
	assert_original v0.3.2
	[ ! -e "$BIN.previous" ] || fail 'raced update created a backup'
	assert_no_lock

	new_case
	build_release v0.4.0 v0.4.0
	FIXTURE_HOLD_MARKER="$CASE_DIR/sync-process-started"
	export FIXTURE_HOLD_MARKER
	"$BIN" --hold > "$CASE_DIR/hold.out" 2>&1 &
	running_pid=$!
	tries=0
	while [ ! -e "$FIXTURE_HOLD_MARKER" ] && [ "$tries" -lt 100 ]; do
		"$REAL_SLEEP" 0.05
		tries=$((tries + 1))
	done
	[ -e "$FIXTURE_HOLD_MARKER" ] || fail 'fixture process did not start'
	run_updater
	assert_status 0 'upgrade while process is running'
	wait "$running_pid" || fail 'already-running process was terminated by replacement'
	assert_original v0.4.0
	assert_no_lock
	pass 'external binary races abort safely and atomic replacement leaves a running process alone'
}

test_interrupt_during_replacement_rolls_back() {
	new_case
	build_release v0.4.0 v0.4.0
	printf 'older backup\n' > "$BIN.previous"
	FAKE_MV_BLOCK=1
	export FAKE_MV_BLOCK
	install_failure_command_wrappers
	/bin/bash "$UPDATER" > "$CASE_DIR/replacing.out" 2>&1 &
	updater_pid=$!
	tries=0
	while [ ! -e "$FAKE_MV_BLOCK_MARKER" ] && [ "$tries" -lt 400 ]; do
		"$REAL_SLEEP" 0.05
		tries=$((tries + 1))
	done
	[ -e "$FAKE_MV_BLOCK_MARKER" ] || fail 'updater did not reach replacement fixture'
	kill -TERM "$updater_pid"
	: > "$FAKE_MV_CONTINUE_FILE"
	if wait "$updater_pid"; then fail 'interrupted replacement reported success'; fi
	assert_original v0.3.1
	[ "$(cat "$BIN.previous")" = 'older backup' ] || fail 'interrupted replacement changed the previous backup'
	assert_no_lock
	pass 'TERM during atomic replacement rolls back the executable and preserves the old backup'
}

test_stale_lock_and_concurrent_updater() {
	new_case
	build_release v0.4.0 v0.4.0
	mkdir "$BIN_DIR/.podsync-updater.lock"
	printf '99999999\n' > "$BIN_DIR/.podsync-updater.lock/pid"
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'existing updater lock was ignored'
	assert_contains "$UPDATE_OUTPUT" 'inspect recovery files' 'existing lock refusal'
	[ -d "$BIN_DIR/.podsync-updater.lock" ] || fail 'updater removed a possibly stale lock automatically'
	assert_original v0.3.1

	rm -rf "$BIN_DIR/.podsync-updater.lock"
	FAKE_BLOCK_ARCHIVE=1
	FAKE_BLOCK_MARKER="$CASE_DIR/download-blocked"
	FAKE_CONTINUE_FILE="$CASE_DIR/continue-download"
	export FAKE_BLOCK_ARCHIVE FAKE_BLOCK_MARKER FAKE_CONTINUE_FILE
	/bin/bash "$UPDATER" > "$CASE_DIR/first.out" 2>&1 &
	first_pid=$!
	tries=0
	while [ ! -e "$FAKE_BLOCK_MARKER" ] && [ "$tries" -lt 200 ]; do
		"$REAL_SLEEP" 0.05
		tries=$((tries + 1))
	done
	[ -e "$FAKE_BLOCK_MARKER" ] || fail 'first updater did not reach blocked download fixture'
	run_updater
	[ "$UPDATE_STATUS" -ne 0 ] || fail 'concurrent updater was not rejected'
	assert_contains "$UPDATE_OUTPUT" 'lock exists' 'concurrent updater refusal'
	: > "$FAKE_CONTINUE_FILE"
	if wait "$first_pid"; then first_status=0; else first_status=$?; fi
	[ "$first_status" = 0 ] || fail "first concurrent updater failed: $(cat "$CASE_DIR/first.out")"
	assert_original v0.4.0
	assert_no_lock
	pass 'atomic lock rejects concurrent and stale invocations without automatic stale-lock deletion'
}

test_interruption_cleanup_and_manual_rollback() {
	new_case
	build_release v0.4.0 v0.4.0
	FAKE_BLOCK_ARCHIVE=1
	FAKE_BLOCK_MARKER="$CASE_DIR/download-blocked"
	FAKE_CONTINUE_FILE="$CASE_DIR/continue-download"
	export FAKE_BLOCK_ARCHIVE FAKE_BLOCK_MARKER FAKE_CONTINUE_FILE
	/bin/bash "$UPDATER" > "$CASE_DIR/interrupted.out" 2>&1 &
	updater_pid=$!
	tries=0
	while [ ! -e "$FAKE_BLOCK_MARKER" ] && [ "$tries" -lt 200 ]; do
		"$REAL_SLEEP" 0.05
		tries=$((tries + 1))
	done
	[ -e "$FAKE_BLOCK_MARKER" ] || fail 'updater did not reach interruptible download fixture'
	kill -TERM "$updater_pid"
	: > "$FAKE_CONTINUE_FILE"
	if wait "$updater_pid"; then
		fail 'terminated updater reported success'
	fi
	assert_original v0.3.1
	assert_no_lock

	new_case
	build_release v0.4.0 v0.4.0
	run_updater
	assert_status 0 'rollback fixture upgrade'
	rollback="$BIN_DIR/.podsync-rollback"
	cp -p "$BIN.previous" "$rollback"
	mv -f "$rollback" "$BIN"
	assert_original v0.3.1
	pass 'interrupted download preserves the old binary; documented manual rollback works'
}

test_environment_requirements_are_bounded() {
	new_case
	build_release v0.4.0 v0.4.0
	run_updater
	assert_status 0 'network option inspection fixture'
	assert_contains "$(cat "$FAKE_CURL_OPTIONS_LOG")" '--connect-timeout 10' 'curl bounds'
	assert_contains "$(cat "$FAKE_CURL_OPTIONS_LOG")" '--max-time 90' 'curl bounds'
	assert_contains "$(cat "$FAKE_CURL_OPTIONS_LOG")" '--retry 2' 'curl bounds'
	assert_contains "$(cat "$FAKE_CURL_OPTIONS_LOG")" '--retry-max-time 180' 'curl bounds'
	assert_sentinels
	pass 'curl operations have connection, transfer, retry-count, and retry-window bounds'
}

if [ "$(/usr/bin/id -u)" = 0 ]; then
	printf 'Tests require an unprivileged user because the updater deliberately rejects root.\n' >&2
	exit 77
fi

test_successful_upgrade_and_state_preservation
test_noop_does_not_download_archive_or_backup
test_numeric_version_comparison_and_downgrade_refusal
test_unknown_and_development_versions_are_refused
test_platform_target_selection
test_unsupported_platforms_fail_before_network
test_root_refusal_precedes_network_lock_and_destination_changes
test_installation_preflight
test_initial_installation_and_upgrade_lifecycle
test_initial_install_creates_local_directory
test_initial_installation_rejections_and_failures
test_initial_installation_destination_safety
test_initial_installation_interrupt_and_concurrency
test_release_lookup_and_network_failures
test_redirects_and_checksum_failures
test_archive_safety_and_executable_validation
test_interrupt_during_replacement_rolls_back
test_version_check_timeout_and_isolation
test_destination_race_and_running_process
test_backup_replacement_failures_and_bounded_rollback
test_stale_lock_and_concurrent_updater
test_interruption_cleanup_and_manual_rollback
test_environment_requirements_are_bounded

printf '\n%d updater tests passed\n' "$TESTS_RUN"
