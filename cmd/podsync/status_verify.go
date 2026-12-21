package main

import (
	"context"
	"fmt"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/rockbox"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
)

func status(ctx context.Context, args []string) error {
	flags, _ := newCommandFlagSet("status", hostConfigFromContext(ctx))
	if help, err := flags.parse(args, nil); err != nil {
		return err
	} else if help {
		return nil
	}
	layout, repository, cfg, err := openDevice(*flags.deviceRoot, "", true, false)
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
	interactiveCandidate := commandInteractive()
	rendererStarted := false
	if interactiveCandidate {
		defer func() {
			if !rendererStarted {
				setCommandOutputMode(logging.OutputMirror)
				setCommandInteractive(false)
			}
		}()
	}
	flags, _ := newCommandFlagSet("verify", hostConfigFromContext(ctx))
	if help, err := flags.parse(args, nil); err != nil {
		return err
	} else if help {
		return nil
	}
	plainOutput := commandPlain() || *flags.plain
	run := func(runContext context.Context, progress *updateProgress) error {
		var report applicationdevice.FileProgressFunc
		if progress != nil {
			report = progress.HandleFile
		}
		var deviceReady func(string)
		if progress != nil {
			deviceReady = progress.SetDeviceReady
		}
		verified, err := verifyDeviceWithProgress(runContext, *flags.deviceRoot, report, deviceReady)
		if err != nil {
			return err
		}
		commandLogger("verify").Info(fmt.Sprintf("Verified %d managed files", verified))
		if progress != nil {
			progress.SetVerifiedFiles(verified)
		}
		return nil
	}
	// Standalone verification is read-only and should not skip device checks on cancellation.
	if !interactiveCandidate || plainOutput || commandQuiet() {
		return run(context.Background(), nil)
	}
	invocation := commandInvocation()
	if invocation == nil || invocation.FileError() != nil {
		if invocation != nil && invocation.FileError() != nil {
			setCommandOutputMode(logging.OutputMirror)
			setCommandInteractive(false)
		}
		return run(context.Background(), nil)
	}
	progressState := newVerifyProgress(time.Now(), invocation.Path())
	progressState.SetStage("Discovering device")
	renderer, err := startUpdateRenderer(progressState)
	if err != nil {
		setCommandOutputMode(logging.OutputMirror)
		setCommandInteractive(false)
		commandLogger("verify").Warn("Terminal progress unavailable: " + err.Error())
		return run(context.Background(), nil)
	}
	setCommandOutputMode(logging.OutputFileOnly)
	rendererStarted = true
	return runWithRenderer(ctx, progressState, renderer, invocation, invocation.FileFailure(), func(context.Context) error {
		return run(context.Background(), progressState)
	})
}

func verifyDevice(deviceRoot string) (int, error) {
	return verifyDeviceWithProgress(context.Background(), deviceRoot, nil, nil)
}
