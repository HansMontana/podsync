package main

import (
	"context"
	"io/fs"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
)

type syncOptions struct {
	deviceRoot         string
	tempDir            string
	maxDownloadSize    int64
	cacheDirectory     string
	cacheMaxBytes      int64
	extractVideoAudio  bool
	dryRun             bool
	repairMetadata     bool
	refreshHadFailures bool
	failedFeedIDs      []int64
	lock               *devicefs.Lock
	identity           fs.FileInfo
}

func sync(ctx context.Context, args []string) error {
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
	settings := hostConfigFromContext(ctx)
	flags, _ := newCommandFlagSet("sync", settings)
	if help, err := flags.parse(args, nil); err != nil {
		return err
	} else if help {
		return nil
	}
	maxDownloadSize, err := hostconfig.BytesFromMiB(*flags.maxDownloadMiB)
	if err != nil {
		return err
	}
	plainOutput := commandPlain() || *flags.plain
	var cacheWarnings []string
	cacheDirectory, cacheMaxBytes, err := hostCacheFromSettings(settings, func(message string) {
		cacheWarnings = append(cacheWarnings, message)
		commandLogger("sync").Warn(message)
	})
	if err != nil {
		return err
	}
	options := syncOptions{
		deviceRoot:        *flags.deviceRoot,
		tempDir:           *flags.tempDir,
		maxDownloadSize:   maxDownloadSize,
		cacheDirectory:    cacheDirectory,
		cacheMaxBytes:     cacheMaxBytes,
		extractVideoAudio: *flags.extractVideoAudio,
		dryRun:            *flags.dryRun,
		repairMetadata:    *flags.repairMetadata,
	}
	if options.dryRun {
		setCommandInteractive(false)
		return syncDeviceContext(ctx, options)
	}
	if !interactiveCandidate || plainOutput || commandQuiet() {
		return syncDeviceContext(ctx, options)
	}
	invocation := commandInvocation()
	if invocation == nil || invocation.FileError() != nil {
		if invocation != nil && invocation.FileError() != nil {
			setCommandOutputMode(logging.OutputMirror)
			setCommandInteractive(false)
		}
		return syncDeviceContext(ctx, options)
	}
	progressState := newSyncProgress(time.Now(), invocation.Path())
	progressState.SetStage("Discovering device")
	for _, warning := range cacheWarnings {
		progressState.AddWarning(warning)
	}
	renderer, err := startUpdateRenderer(progressState)
	if err != nil {
		setCommandOutputMode(logging.OutputMirror)
		setCommandInteractive(false)
		commandLogger("sync").Warn("Terminal progress unavailable: " + err.Error())
		return syncDeviceContext(ctx, options)
	}
	setCommandOutputMode(logging.OutputFileOnly)
	rendererStarted = true
	return runWithRenderer(ctx, progressState, renderer, invocation, invocation.FileFailure(), func(ctx context.Context) error {
		return syncDeviceContext(ctx, options)
	})
}

func syncDevice(options syncOptions) error {
	return syncDeviceContext(context.Background(), options)
}
