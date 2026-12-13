package main

import (
	"fmt"
	"os"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
)

func maybeRequestRockboxTagCacheUpdate(layout devicefs.Layout, enabled, mediaChanged, pending bool) error {
	if !enabled || (!mediaChanged && !pending) {
		return nil
	}
	if err := layout.SavePendingTagCacheUpdate(); err != nil {
		return fmt.Errorf("save pending Rockbox TagCache update: %w", err)
	}
	if err := layout.RequestTagCacheUpdate(); err != nil {
		return fmt.Errorf("request Rockbox TagCache update: %w", err)
	}
	if err := layout.ClearPendingTagCacheUpdate(); err != nil {
		return fmt.Errorf("clear pending Rockbox TagCache update: %w", err)
	}
	return nil
}

func prepareTempDirectory(parent string) (string, error) {
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("create temporary directory parent: %w", err)
	}
	runDir, err := os.MkdirTemp(parent, "podsync-run-")
	if err != nil {
		return "", fmt.Errorf("create per-run temporary directory: %w", err)
	}
	return runDir, nil
}
