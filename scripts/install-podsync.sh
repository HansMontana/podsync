#!/usr/bin/env bash
set -euo pipefail
LC_ALL=C
export LC_ALL
umask 077

RELEASES_URL='https://github.com/HansMontana/podsync/releases'
LATEST_URL="$RELEASES_URL/latest"
VERSION_CHECK_TIMEOUT=15
CONNECT_TIMEOUT=10
TRANSFER_TIMEOUT=90
RETRY_WINDOW=180

fail() {
	printf 'podsync updater: %s\n' "$*" >&2
	exit 1
}

case "${HOME:-}" in
	/*) ;;
	*) fail 'HOME must be set to an absolute path' ;;
esac

command -v id >/dev/null 2>&1 || fail 'required utility not found: id'
command -v uname >/dev/null 2>&1 || fail 'required utility not found: uname'
command -v mkdir >/dev/null 2>&1 || fail 'required utility not found: mkdir'
if [ "$(id -u)" = 0 ]; then
	fail 'do not run this installer as root'
fi

HOME_DIR="$(cd -P "$HOME" 2>/dev/null && pwd -P)" || fail 'cannot resolve HOME'
LOCAL_DIR="$HOME_DIR/.local"
BIN_DIR="$LOCAL_DIR/bin"
BIN="$BIN_DIR/podsync"

if [ -L "$LOCAL_DIR" ]; then
	fail 'refusing a symlinked ~/.local directory'
fi
if [ ! -d "$LOCAL_DIR" ]; then
	if [ -e "$LOCAL_DIR" ] || ! mkdir "$LOCAL_DIR" 2>/dev/null; then
		[ -d "$LOCAL_DIR" ] || fail "cannot create installation directory: $LOCAL_DIR"
	fi
fi
if [ -L "$LOCAL_DIR" ] || [ ! -O "$LOCAL_DIR" ]; then
	fail "expected a user-owned directory: $LOCAL_DIR"
fi

if [ -L "$BIN_DIR" ]; then
	fail 'refusing a symlinked ~/.local/bin installation directory'
fi
if [ ! -d "$BIN_DIR" ]; then
	if [ -e "$BIN_DIR" ] || ! mkdir "$BIN_DIR" 2>/dev/null; then
		[ -d "$BIN_DIR" ] || fail "cannot create installation directory: $BIN_DIR"
	fi
fi
if [ -L "$BIN_DIR" ] || [ ! -d "$BIN_DIR" ] || [ ! -O "$BIN_DIR" ] || [ ! -w "$BIN_DIR" ]; then
	fail "expected a user-owned, writable directory: $BIN_DIR"
fi
if [ -L "$LOCAL_DIR" ] || [ ! -O "$LOCAL_DIR" ]; then
	fail "expected a user-owned directory: $LOCAL_DIR"
fi

if [ -L "$BIN" ]; then
	fail "refusing a symbolic-link destination: $BIN"
elif [ -e "$BIN" ]; then
	if [ ! -f "$BIN" ] || [ ! -x "$BIN" ] || [ ! -O "$BIN" ]; then
		fail "expected a user-owned regular executable: $BIN"
	fi
	INSTALL_MODE=upgrade
else
	INSTALL_MODE=install
fi
PREVIOUS="$BIN.previous"
if [ -L "$PREVIOUS" ] ||
	{ [ -e "$PREVIOUS" ] && { [ ! -f "$PREVIOUS" ] || [ ! -O "$PREVIOUS" ]; }; }; then
	fail "refusing an unexpected rollback path: $PREVIOUS"
fi

path_binary="$(command -v podsync 2>/dev/null || true)"
if [ -n "$path_binary" ] && [ "$path_binary" != "$BIN" ]; then
	printf 'warning: PATH resolves podsync to %s; this updater changes only %s\n' \
		"$path_binary" "$BIN" >&2
fi

case "$(uname -s)" in
	Linux)
		case "$(uname -m)" in
			x86_64|amd64) target='linux-amd64' ;;
			aarch64|arm64) target='linux-arm64' ;;
			*) fail "unsupported Linux architecture: $(uname -m)" ;;
		esac
		;;
	Darwin)
		case "$(uname -m)" in
			arm64) target='darwin-arm64' ;;
			x86_64)
				if command -v sysctl >/dev/null 2>&1 &&
					[ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
					target='darwin-arm64'
				else
					target='darwin-amd64'
				fi
				;;
			*) fail "unsupported macOS architecture: $(uname -m)" ;;
		esac
		;;
	*) fail "unsupported operating system: $(uname -s)" ;;
esac

for utility in awk chmod cmp cp curl install mkdir mkfifo mktemp mv rm sort tar; do
	if ! command -v "$utility" >/dev/null 2>&1; then
		fail "required utility not found: $utility"
	fi
done
if [ "$target" = linux-amd64 ] || [ "$target" = linux-arm64 ]; then
	command -v sha256sum >/dev/null 2>&1 || fail 'required utility not found: sha256sum'
else
	command -v shasum >/dev/null 2>&1 || fail 'required utility not found: shasum'
fi
command -v sleep >/dev/null 2>&1 || fail 'required utility not found: sleep'

hash_file() {
	if [ "$target" = linux-amd64 ] || [ "$target" = linux-arm64 ]; then
		sha256sum "$1" | awk '{ print tolower($1) }'
	else
		shasum -a 256 "$1" | awk '{ print tolower($1) }'
	fi
}

compare_decimal() {
	local left="$1"
	local right="$2"

	if [ "${#left}" -lt "${#right}" ]; then
		printf '%s\n' -1
	elif [ "${#left}" -gt "${#right}" ]; then
		printf '%s\n' 1
	elif [ "$left" = "$right" ]; then
		printf '%s\n' 0
	elif [[ "$left" < "$right" ]]; then
		printf '%s\n' -1
	else
		printf '%s\n' 1
	fi
}

compare_versions() {
	local left_major left_minor left_patch
	local right_major right_minor right_patch
	local left_component right_component result component
	local IFS=.

	read -r left_major left_minor left_patch <<< "${1#v}"
	read -r right_major right_minor right_patch <<< "${2#v}"

	for component in 1 2 3; do
		case "$component" in
			1) left_component="$left_major"; right_component="$right_major" ;;
			2) left_component="$left_minor"; right_component="$right_minor" ;;
			3) left_component="$left_patch"; right_component="$right_patch" ;;
		esac
		result="$(compare_decimal "$left_component" "$right_component")"
		if [ "$result" != 0 ]; then
			printf '%s\n' "$result"
			return
		fi
	done
	printf '%s\n' 0
}

parse_version_output() {
	local output_file="$1"
	local line version

	line="$(awk 'NR == 1 { line = $0 } NR > 1 { extra = 1 } END { if (NR != 1 || extra) exit 1; print line }' "$output_file")" || return 1
	case "$line" in
		'podsync '*) version="${line#podsync }" ;;
		*) return 1 ;;
	esac
	if [[ "$version" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
		printf '%s\n' "$version"
		return 0
	fi
	return 1
}

LOCK_DIR="$BIN_DIR/.podsync-updater.lock"
LOCK_HELD=0
LOCK_PRESERVE=0
WORK_DIR=''
STAGE=''
BACKUP_CANDIDATE=''
REPLACING=0
STAGED_HASH=''
CHECK_PID=''
WATCHDOG_PID=''
WATCH_FIFO=''
WATCH_FD_OPEN=0
WATCH_CANCEL_MARKER=''
WATCH_TIMEOUT_MARKER=''
WATCH_STARTING=0

cleanup() {
	local exit_status="$?"
	trap - EXIT HUP INT TERM

	if [ -n "$WATCHDOG_PID" ]; then
		: > "$WATCH_CANCEL_MARKER" 2>/dev/null || true
		if [ "$WATCH_FD_OPEN" = 1 ]; then
			exec 9>&-
			WATCH_FD_OPEN=0
		else
			kill -TERM "$WATCHDOG_PID" 2>/dev/null || true
		fi
	fi
	if [ -n "$CHECK_PID" ]; then
		kill -TERM "$CHECK_PID" 2>/dev/null || true
		sleep 1 || true
		kill -KILL "$CHECK_PID" 2>/dev/null || true
		wait "$CHECK_PID" 2>/dev/null || true
		CHECK_PID=''
	fi
	if [ -n "$WATCHDOG_PID" ]; then
		wait "$WATCHDOG_PID" 2>/dev/null || true
		WATCHDOG_PID=''
	elif [ "$WATCH_STARTING" = 1 ] && [ -n "$WATCH_FIFO" ]; then
		WATCHDOG_PID="$!"
		kill -TERM "$WATCHDOG_PID" 2>/dev/null || true
		wait "$WATCHDOG_PID" 2>/dev/null || true
		WATCHDOG_PID=''
	fi

	if [ "$REPLACING" = 1 ]; then
		if [ "$INSTALL_MODE" = install ]; then
			if [ -n "$STAGED_HASH" ] && [ -f "$BIN" ] && [ ! -L "$BIN" ] &&
				[ "$(hash_file "$BIN" 2>/dev/null || true)" = "$STAGED_HASH" ]; then
				if rm -f "$BIN"; then
					printf 'podsync installer: interrupted initial installation removed\n' >&2
				else
					printf 'podsync installer: could not remove interrupted installation; recovery files remain in %s\n' "$LOCK_DIR" >&2
					LOCK_PRESERVE=1
				fi
			fi
		elif [ -n "$BACKUP_CANDIDATE" ] && [ -f "$BACKUP_CANDIDATE" ]; then
			if mv -f "$BACKUP_CANDIDATE" "$BIN"; then
				printf 'podsync updater: interrupted replacement rolled back\n' >&2
				REPLACING=0
				BACKUP_CANDIDATE=''
			else
				printf 'podsync updater: rollback failed; recovery files remain in %s\n' "$LOCK_DIR" >&2
				LOCK_PRESERVE=1
			fi
		fi
	fi

	if [ "$LOCK_HELD" = 1 ] && [ "$LOCK_PRESERVE" = 0 ]; then
		rm -rf "$LOCK_DIR"
	fi
	exit "$exit_status"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

if ! mkdir "$LOCK_DIR" 2>/dev/null; then
	owner_pid='unknown'
	if [ -r "$LOCK_DIR/pid" ]; then
		IFS= read -r owner_pid < "$LOCK_DIR/pid" || true
	fi
	fail "lock exists at $LOCK_DIR (recorded PID: $owner_pid); if stale, inspect recovery files and verify the PID before removing it"
fi
LOCK_HELD=1
printf '%s\n' "$$" > "$LOCK_DIR/pid" || fail "cannot write lock owner to $LOCK_DIR"
printf '%s\n' "$INSTALL_MODE" > "$LOCK_DIR/mode" || fail "cannot write operation mode to $LOCK_DIR"
printf '%s\n' 'preparing' > "$LOCK_DIR/phase"

WORK_DIR="$LOCK_DIR/work"
mkdir "$WORK_DIR" || fail 'cannot create private working directory'
mkdir -p "$WORK_DIR/home" "$WORK_DIR/config" "$WORK_DIR/cache" \
	"$WORK_DIR/state" "$WORK_DIR/data" "$WORK_DIR/tmp"

VERSION_OUTPUT="$WORK_DIR/installed-version.out"
VERSION_ERROR="$WORK_DIR/installed-version.err"

run_version_check() {
	local binary="$1"
	local output_file="$2"
	local error_file="$3"
	local status timed_out

	WATCH_FIFO="$WORK_DIR/version-check.$$.fifo"
	WATCH_CANCEL_MARKER="$WORK_DIR/version-check.$$.cancelled"
	WATCH_TIMEOUT_MARKER="$WORK_DIR/version-check.$$.timed-out"
	rm -f "$WATCH_CANCEL_MARKER" "$WATCH_TIMEOUT_MARKER"
	mkfifo "$WATCH_FIFO"
	(
		cd "$WORK_DIR" || exit 1
		export HOME="$WORK_DIR/home"
		export XDG_CONFIG_HOME="$WORK_DIR/config"
		export XDG_CACHE_HOME="$WORK_DIR/cache"
		export XDG_STATE_HOME="$WORK_DIR/state"
		export XDG_DATA_HOME="$WORK_DIR/data"
		export TMPDIR="$WORK_DIR/tmp"
		exec "$binary" --version
	) > "$output_file" 2> "$error_file" &
	CHECK_PID=$!

	WATCH_STARTING=1
	(
		if IFS= read -r -t "$VERSION_CHECK_TIMEOUT" _ < "$WATCH_FIFO"; then
			exit 0
		fi
		if [ -f "$WATCH_CANCEL_MARKER" ] || ! kill -0 "$CHECK_PID" 2>/dev/null; then
			exit 0
		fi
		: > "$WATCH_TIMEOUT_MARKER"
		kill -TERM "$CHECK_PID" 2>/dev/null || exit 0
		sleep 1 || true
		kill -KILL "$CHECK_PID" 2>/dev/null || true
	) &
	WATCHDOG_PID=$!
	exec 9> "$WATCH_FIFO"
	WATCH_FD_OPEN=1
	WATCH_STARTING=0

	if wait "$CHECK_PID"; then
		status=0
	else
		status=$?
	fi
	CHECK_PID=''
	: > "$WATCH_CANCEL_MARKER"
	exec 9>&-
	WATCH_FD_OPEN=0
	wait "$WATCHDOG_PID" 2>/dev/null || true
	WATCHDOG_PID=''

	if [ -f "$WATCH_TIMEOUT_MARKER" ]; then
		timed_out=1
	else
		timed_out=0
	fi
	rm -f "$WATCH_FIFO" "$WATCH_CANCEL_MARKER" "$WATCH_TIMEOUT_MARKER"
	WATCH_FIFO=''
	WATCH_CANCEL_MARKER=''
	WATCH_TIMEOUT_MARKER=''
	[ "$timed_out" = 0 ] || return 124
	return "$status"
}

checksum_for() {
	local file_name="$1"
	local checksum_file="$2"
	awk -v wanted="$file_name" '
		$2 == wanted { count++; hash = tolower($1) }
		END {
			if (count != 1 || length(hash) != 64 || hash !~ /^[[:xdigit:]]+$/) exit 1
			print hash
		}
	' "$checksum_file"
}

validate_release_download_url() {
	case "$1" in
		https://github.com/HansMontana/podsync/releases/download/*|https://*.githubusercontent.com/*)
			;;
		*) fail "unexpected release download redirect target: $1" ;;
	esac
}

curl_bounded() {
	curl --fail --silent --show-error --location \
		--proto '=https' --proto-redir '=https' --max-redirs 5 \
		--connect-timeout "$CONNECT_TIMEOUT" --max-time "$TRANSFER_TIMEOUT" \
		--retry 2 --retry-max-time "$RETRY_WINDOW" \
		"$@"
}

printf 'podsync %s\n\nPlatform: %s\n' "$INSTALL_MODE" "$target"
installed_version=''
installed_hash=''
if [ "$INSTALL_MODE" = install ]; then
	printf 'No existing installation at %s\n' "$BIN"
	printf 'Checking latest stable release...\n'
else
	printf 'Checking installed version...\n'
	installed_hash="$(hash_file "$BIN")"
	if run_version_check "$BIN" "$VERSION_OUTPUT" "$VERSION_ERROR"; then
		:
	else
		status=$?
		if [ "$status" = 124 ]; then
			fail "installed executable did not finish --version within ${VERSION_CHECK_TIMEOUT}s"
		fi
		fail "could not determine installed version (exit status $status); refusing to replace it"
	fi
	if ! installed_version="$(parse_version_output "$VERSION_OUTPUT")"; then
		output="$(awk 'NR == 1 { print; exit }' "$VERSION_OUTPUT")"
		if [ "$output" = 'podsync dev' ]; then
			fail 'installed executable is a development build; refusing to replace it'
		fi
		fail 'installed executable has an unknown version format; refusing to replace it'
	fi
	if [ "$(hash_file "$BIN")" != "$installed_hash" ]; then
		fail 'installed executable changed during version checking; refusing to replace it'
	fi
	printf 'Installed version: %s\n' "$installed_version"
fi

if ! latest_url="$(curl_bounded --output /dev/null --write-out '%{url_effective}' "$LATEST_URL")"; then
	fail 'could not resolve GitHub latest release'
fi
case "$latest_url" in
	https://github.com/HansMontana/podsync/releases/tag/*) ;;
	*) fail "unexpected latest-release redirect: $latest_url" ;;
esac
latest_tag="${latest_url##*/}"
if ! [[ "$latest_tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
	fail "latest release has an unexpected stable tag: $latest_tag"
fi
printf 'Latest release:    %s\n' "$latest_tag"

if [ "$INSTALL_MODE" = upgrade ]; then
	version_order="$(compare_versions "$installed_version" "$latest_tag")"
	case "$version_order" in
		0)
			printf '\npodsync %s is already installed.\nNo changes required.\n' "$latest_tag"
			exit 0
			;;
		1) fail "installed version $installed_version is newer than $latest_tag; refusing to downgrade" ;;
		-1)
			printf 'Release notes: %s\n' "https://github.com/HansMontana/podsync/releases/tag/$latest_tag"
			;;
		*) fail 'internal version comparison failed' ;;
	esac
fi

archive="podsync_${latest_tag#v}_${target}.tar.gz"
release_base="$RELEASES_URL/download/$latest_tag"
archive_path="$WORK_DIR/$archive"
checksums_path="$WORK_DIR/checksums.txt"

printf '\nDownloading release...\n'
if ! checksum_url="$(curl_bounded --output "$checksums_path" --write-out '%{url_effective}' "$release_base/checksums.txt")"; then
	fail 'failed to download release checksums'
fi
validate_release_download_url "$checksum_url"
expected_hash="$(checksum_for "$archive" "$checksums_path")" || fail "missing, malformed, or duplicate checksum entry for $archive"
if ! archive_url="$(curl_bounded --output "$archive_path" --write-out '%{url_effective}' "$release_base/$archive")"; then
	fail "failed to download $archive"
fi
validate_release_download_url "$archive_url"

actual_hash="$(hash_file "$archive_path")"
[ "$actual_hash" = "$expected_hash" ] || fail "checksum verification failed for $archive"
printf 'Verifying checksum... OK\n'

printf '%s\n' LICENSE device.template.toml host.template.toml podsync > "$WORK_DIR/expected-members"
if ! tar -tzf "$archive_path" > "$WORK_DIR/archive-members"; then
	fail 'release archive is not a readable gzip tar archive'
fi
LC_ALL=C sort "$WORK_DIR/archive-members" > "$WORK_DIR/archive-members.sorted"
LC_ALL=C sort "$WORK_DIR/expected-members" > "$WORK_DIR/expected-members.sorted"
if ! cmp -s "$WORK_DIR/archive-members.sorted" "$WORK_DIR/expected-members.sorted"; then
	fail 'archive contains missing, duplicate, or unexpected members'
fi
if ! tar -tvzf "$archive_path" > "$WORK_DIR/archive-details"; then
	fail 'could not inspect release archive member types'
fi
if ! awk '
	BEGIN {
		expected["LICENSE"] = 1
		expected["device.template.toml"] = 1
		expected["host.template.toml"] = 1
		expected["podsync"] = 1
	}
	{
		name = $NF
		if (substr($0, 1, 1) != "-" || !(name in expected) || ++seen[name] != 1) bad = 1
		total++
	}
	END {
		if (bad || total != 4) exit 1
		for (name in expected) if (seen[name] != 1) exit 1
	}
' "$WORK_DIR/archive-details"; then
	fail 'archive members must be exactly four regular files; links and other types are rejected'
fi

# Stream only the exact root member to a private regular file. Nothing from the
# archive is extracted by pathname, so archive links cannot write elsewhere.
if ! tar -xOzf "$archive_path" podsync > "$WORK_DIR/podsync"; then
	fail 'could not stream the podsync executable from the archive'
fi
if [ ! -s "$WORK_DIR/podsync" ]; then
	fail 'archive executable is empty'
fi
chmod 700 "$WORK_DIR/podsync"

printf 'Verifying executable...\n'
if run_version_check "$WORK_DIR/podsync" "$WORK_DIR/downloaded-version.out" "$WORK_DIR/downloaded-version.err"; then
	:
else
	status=$?
	if [ "$status" = 124 ]; then
		fail "downloaded executable did not finish --version within ${VERSION_CHECK_TIMEOUT}s"
	fi
	fail "downloaded executable failed its --version check (exit status $status)"
fi
if ! downloaded_version="$(parse_version_output "$WORK_DIR/downloaded-version.out")"; then
	fail 'downloaded executable returned an invalid version string'
fi
[ "$downloaded_version" = "$latest_tag" ] || fail "archive contains $downloaded_version, expected $latest_tag"
printf 'Verifying executable... OK\n'

set_phase() {
	local phase="$1"
	printf '%s\n' "$phase" > "$LOCK_DIR/phase.tmp"
	mv -f "$LOCK_DIR/phase.tmp" "$LOCK_DIR/phase"
}

set_phase staged
STAGE="$LOCK_DIR/podsync.new"
if [ "$INSTALL_MODE" = upgrade ]; then
	BACKUP_CANDIDATE="$LOCK_DIR/podsync.previous.new"
fi
if [ -e "$STAGE" ] || { [ -n "$BACKUP_CANDIDATE" ] && [ -e "$BACKUP_CANDIDATE" ]; }; then
	fail "staging files already exist in $LOCK_DIR; inspect this interrupted operation before continuing"
fi
install -m 755 "$WORK_DIR/podsync" "$STAGE"
STAGED_HASH="$(hash_file "$STAGE")"
if [ "$INSTALL_MODE" = upgrade ]; then
	cp -p "$BIN" "$BACKUP_CANDIDATE" || fail 'could not stage the previous executable for backup'
	cmp -s "$BIN" "$BACKUP_CANDIDATE" || fail 'staged backup does not match the installed executable'
	if [ "$(hash_file "$BIN")" != "$installed_hash" ]; then
		fail 'installed executable changed during the update; refusing to replace it'
	fi
elif [ -e "$BIN" ] || [ -L "$BIN" ]; then
	fail "destination appeared during installation; refusing to replace it: $BIN"
fi

set_phase replacing
REPLACING=1
if ! mv -f "$STAGE" "$BIN"; then
	fail 'atomic executable replacement failed'
fi
STAGE=''

if [ "$INSTALL_MODE" = upgrade ]; then
	set_phase saving-backup
	if ! mv -f "$BACKUP_CANDIDATE" "$PREVIOUS"; then
		fail 'could not promote the rollback backup; the updater will restore the previous executable'
	fi
	BACKUP_CANDIDATE=''
fi
REPLACING=0
set_phase complete

if [ "$INSTALL_MODE" = install ]; then
	printf '\nInstalled podsync %s at %s\n' "$latest_tag" "$BIN"
	if ! awk -v path="${PATH:-}" -v directory="$BIN_DIR" '
		BEGIN {
			count = split(path, entries, ":")
			for (i = 1; i <= count; i++) if (entries[i] == directory) found = 1
			exit !found
		}
	'; then
		printf '\nAdd ~/.local/bin to PATH. For this session, run:\n  export PATH="%s:$%s"\n' "$BIN_DIR" PATH
		case "${SHELL##*/}" in
			bash) printf 'For future Bash sessions, add that export to ~/.bashrc (and your login startup file if needed).\n' ;;
			zsh) printf 'For future Zsh sessions, add that export to ~/.zshrc.\n' ;;
			*) printf 'Add that export to your shell startup file for future sessions.\n' ;;
		esac
	fi
	printf '\nNext steps:\n'
	printf '  User guide: https://github.com/HansMontana/podsync/blob/main/docs/user-guide.md\n'
	printf '  Host template: %s/download/host.template.toml\n' "$RELEASES_URL/latest"
	printf '  Device template: %s/download/device.template.toml\n' "$RELEASES_URL/latest"
	printf '  Release notes: %s/latest\n' "$RELEASES_URL"
	printf '  Device initialization: https://github.com/HansMontana/podsync/blob/main/README.md#first-sync\n'
	printf '  Runtime: prebuilt binary includes SQLite; FFmpeg and ffprobe are optional for video-audio extraction.\n'
else
	printf '\nUpdated podsync from %s to %s\nBackup: %s\n' \
		"$installed_version" "$latest_tag" "$PREVIOUS"
fi
