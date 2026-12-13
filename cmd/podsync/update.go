package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
)

func update(ctx context.Context, args []string) error {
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
	flags := newFlagSet("update", "Usage: podsync update [-d, --device-root PATH] [-T, --temp-dir PATH] [-m, --max-download-mib N] [-r, --repair-metadata] [-e, --extract-video-audio] [-p, --plain]")
	deviceRoot := flags.StringOption("device-root", "d", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
	tempDir := flags.StringOption("temp-dir", "T", settings.Temp.Directory, "host-side temporary directory parent")
	maxDownloadMiB := flags.Int64Option("max-download-mib", "m", settings.Downloads.MaxSizeMiB, "maximum download size in MiB")
	repairMetadata := flags.BoolOption("repair-metadata", "r", false, "inspect existing MP3 tags and repair missing fields")
	extractVideoAudio := flags.BoolOption("extract-video-audio", "e", false, "extract audio from video responses for audio-declared feeds")
	plainOption := flags.BoolOption("plain", "p", false, "use append-only diagnostic output without animation or styling")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	plainOutput := commandPlain() || *plainOption
	maxDownloadSize, err := hostconfig.BytesFromMiB(*maxDownloadMiB)
	if err != nil {
		return err
	}
	var cacheWarnings []string
	cacheDirectory, cacheMaxBytes, err := hostCacheFromSettings(settings, func(message string) {
		cacheWarnings = append(cacheWarnings, message)
		commandLogger("update").Warn(message)
	})
	if err != nil {
		return err
	}
	options := updateOptions{
		deviceRoot:        *deviceRoot,
		tempDir:           *tempDir,
		maxDownloadSize:   maxDownloadSize,
		cacheDirectory:    cacheDirectory,
		cacheMaxBytes:     cacheMaxBytes,
		extractVideoAudio: *extractVideoAudio,
		repairMetadata:    *repairMetadata,
	}
	if interactiveCandidate && plainOutput {
		setCommandOutputMode(logging.OutputMirror)
		setCommandInteractive(false)
		interactiveCandidate = false
	}
	if !interactiveCandidate || plainOutput || commandQuiet() {
		return runUpdate(ctx, options)
	}
	invocation := commandInvocation()
	if invocation == nil || invocation.FileError() != nil {
		if invocation != nil && invocation.FileError() != nil {
			setCommandOutputMode(logging.OutputMirror)
			setCommandInteractive(false)
		}
		return runUpdate(ctx, options)
	}
	progressState := newUpdateProgress(time.Now(), invocation.Path())
	progressState.SetStage("Discovering device")
	for _, warning := range cacheWarnings {
		progressState.AddWarning(warning)
	}
	renderer, err := startUpdateRenderer(progressState)
	if err != nil {
		setCommandOutputMode(logging.OutputMirror)
		setCommandInteractive(false)
		commandLogger("update").Warn("Terminal progress unavailable: " + err.Error())
		return runUpdate(ctx, options)
	}
	rendererStarted = true
	return runUpdateWithRenderer(ctx, options, progressState, renderer, invocation, invocation.FileFailure(), runUpdate)
}

type updateOptions struct {
	deviceRoot        string
	tempDir           string
	maxDownloadSize   int64
	cacheDirectory    string
	cacheMaxBytes     int64
	extractVideoAudio bool
	repairMetadata    bool
	lock              *devicefs.Lock
	identity          fs.FileInfo
}

func runUpdate(ctx context.Context, options updateOptions) error {
	logger := commandLogger("update")
	progressState := updateProgressFromContext(ctx)
	started := time.Now()
	logger.Info("Starting update")
	if progressState != nil {
		progressState.SetStage("Discovering device")
	}
	deviceSetupStarted := time.Now()
	logger.Info("Preparing device access")
	resolvedRoot, identity, err := devicefs.ResolveRootIdentity(options.deviceRoot)
	if err != nil {
		return err
	}
	if options.identity != nil {
		if err := devicefs.VerifyRootIdentity(resolvedRoot, options.identity); err != nil {
			return fmt.Errorf("verify detected device: %w", err)
		}
		identity = options.identity
	}
	lock := options.lock
	if lock == nil {
		lock, err = devicefs.AcquireLock(resolvedRoot)
	}
	if err != nil {
		return err
	}
	if options.lock == nil {
		defer lock.Close()
	}
	if progressState != nil {
		progressState.SetDeviceReady(resolvedRoot)
	}
	logger.Info(fmt.Sprintf("Device access ready in %s", time.Since(deviceSetupStarted).Round(time.Millisecond)))
	refreshReport, err := reconcileDeviceWithLockContext(ctx, resolvedRoot, "", nil, true, lock)
	if err != nil {
		return fmt.Errorf("update refresh: %w", err)
	}
	refreshErr := refreshReport.FailureError()
	if progressState != nil {
		progressState.SetRefreshReport(refreshReport)
		progressState.SetStage("Synchronizing selected media")
	}
	logger.Info("Refresh complete")
	logger.Info(fmt.Sprintf("Feeds succeeded: %d", refreshReport.Refreshed))
	logger.Info(fmt.Sprintf("Feeds failed: %d", len(refreshReport.Failures)))
	if refreshErr != nil {
		logger.Warn("Refresh had failures")
		logger.Warn("Continuing with available feed data")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := devicefs.VerifyRootIdentity(resolvedRoot, identity); err != nil {
		return fmt.Errorf("before update sync: %w", err)
	}
	failedFeedIDs := make([]int64, 0, len(refreshReport.Failures))
	for _, failure := range refreshReport.Failures {
		failedFeedIDs = append(failedFeedIDs, failure.FeedID)
	}
	syncErr := syncDeviceContext(ctx, syncOptions{deviceRoot: resolvedRoot, tempDir: options.tempDir, maxDownloadSize: options.maxDownloadSize, cacheDirectory: options.cacheDirectory, cacheMaxBytes: options.cacheMaxBytes, extractVideoAudio: options.extractVideoAudio, repairMetadata: options.repairMetadata, refreshHadFailures: len(refreshReport.Failures) > 0, failedFeedIDs: failedFeedIDs, lock: lock, identity: identity})
	var syncPartial *partialCompletionError
	if syncErr != nil && !errors.As(syncErr, &syncPartial) {
		return fmt.Errorf("update sync: %w", syncErr)
	}
	if syncErr != nil {
		logger.Warn("Sync completed with partial success")
	} else {
		logger.Info("Sync complete")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := devicefs.VerifyRootIdentity(resolvedRoot, identity); err != nil {
		return fmt.Errorf("before update verification: %w", err)
	}
	if progressState != nil {
		progressState.SetStage("Verifying device contents")
	}
	var verified int
	if progressState != nil {
		verified, err = verifyDeviceWithProgress(ctx, resolvedRoot, progressState.HandleFile)
	} else {
		verified, err = verifyDevice(resolvedRoot)
	}
	if err != nil {
		return fmt.Errorf("update verification: %w", err)
	}
	logger.Info("Device verification complete")
	logger.Info(fmt.Sprintf("Managed files verified: %d", verified))
	if progressState != nil {
		progressState.SetVerifiedFiles(verified)
	}
	if refreshErr != nil || syncErr != nil {
		logger.Warn(fmt.Sprintf("Update completed with partial success in %s", time.Since(started).Round(time.Millisecond)))
		var failures []error
		if refreshErr != nil {
			failures = append(failures, fmt.Errorf("feed refresh: %w", refreshErr))
		}
		if syncErr != nil {
			failures = append(failures, syncErr)
		}
		return partialCompletion(errors.Join(failures...))
	}
	logger.Info(fmt.Sprintf("Update complete in %s", time.Since(started).Round(time.Millisecond)))
	return nil
}
