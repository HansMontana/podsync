package main

import (
	"context"
	"fmt"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/rockbox"
)

func status(ctx context.Context, args []string) error {
	flags := newFlagSet("status", "Usage: podsync status [-d, --device-root PATH]")
	deviceRoot := flags.StringOption("device-root", "d", hostConfigFromContext(ctx).Device.Root, "mounted iPod root (auto-detected if omitted)")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	layout, repository, cfg, err := openDevice(*deviceRoot, "", true, false)
	if err != nil {
		return err
	}
	defer repository.Close()
	logger := commandLogger("status")
	current, err := repository.Load()
	if err != nil {
		return err
	}
	logger.Info(fmt.Sprintf("Feeds: %d", len(current.Feeds)))
	logger.Info(fmt.Sprintf("Episodes: %d", len(current.Episodes)))
	records, warnings, err := loadPlaybackRecords(layout)
	if err != nil {
		return fmt.Errorf("load playback state: %w", err)
	}
	for _, warning := range warnings {
		logger.Warn(warning.Error())
	}
	logger.Info(fmt.Sprintf("Playback records: %d", len(records)))
	logicalIDs, err := cfg.LogicalFeedIDs(current)
	if err != nil {
		return err
	}
	managed, err := layout.LoadManagedPaths()
	if err != nil {
		return err
	}
	resolver := media.Resolver(logicalIDs).WithManagedPaths(current.Episodes, managed)
	states := rockbox.ForEpisodesWithResolver(current.Episodes, records, resolver)
	played := 0
	skipped := 0
	consumed := 0
	for _, state := range states {
		if state.Played() {
			played++
		}
		if state.Skipped {
			skipped++
		}
		if state.Consumed() {
			consumed++
		}
	}
	logger.Info(fmt.Sprintf("Played: %d", played))
	logger.Info(fmt.Sprintf("Skipped: %d", skipped))
	logger.Info(fmt.Sprintf("Consumed: %d", consumed))
	return nil
}

func verify(ctx context.Context, args []string) error {
	flags := newFlagSet("verify", "Usage: podsync verify [-d, --device-root PATH]")
	deviceRoot := flags.StringOption("device-root", "d", hostConfigFromContext(ctx).Device.Root, "mounted iPod root (auto-detected if omitted)")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	verified, err := verifyDevice(*deviceRoot)
	if err != nil {
		return err
	}
	commandLogger("verify").Info(fmt.Sprintf("Verified %d managed files", verified))
	return nil
}

func verifyDevice(deviceRoot string) (int, error) {
	return verifyDeviceWithProgress(context.Background(), deviceRoot, nil)
}
