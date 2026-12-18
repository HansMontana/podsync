#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 2 ]]; then
	printf 'Usage: %s MOUNTED_TEST_ROOT FAT32|exFAT\n' "$0" >&2
	exit 2
fi

root=$1
label=$2
case "$label" in
	FAT32|exFAT) ;;
	*) printf 'Unsupported test label %q; use FAT32 or exFAT\n' "$label" >&2; exit 2 ;;
esac

if [[ ! -d "$root" || -L "$root" ]]; then
	printf 'Test root must be an existing real directory: %s\n' "$root" >&2
	exit 2
fi

root=$(cd "$root" && pwd -P)
PODSYNC_FAT_TEST_ROOT="$root" PODSYNC_FAT_TEST_LABEL="$label" \
	go test -count=1 -run '^TestMountedFATPublication$' ./internal/adapters/devicefs
