package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
)

func update(ctx context.Context, args []string) error {
	settings := hostConfigFromContext(ctx)
	flags := newFlagSet("update", "Usage: podsync update [-d, --device-root PATH] [-T, --temp-dir PATH] [-m, --max-download-mib N] [-r, --repair-metadata] [-e, --extract-video-audio]")
	deviceRoot := flags.StringOption("device-root", "d", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
	tempDir := flags.StringOption("temp-dir", "T", settings.Temp.Directory, "host-side temporary directory parent")
	maxDownloadMiB := flags.Int64Option("max-download-mib", "m", settings.Downloads.MaxSizeMiB, "maximum download size in MiB")
	repairMetadata := flags.BoolOption("repair-metadata", "r", false, "inspect existing MP3 tags and repair missing fields")
	extractVideoAudio := flags.BoolOption("extract-video-audio", "e", false, "extract audio from video responses for audio-declared feeds")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	maxDownloadSize, err := hostconfig.BytesFromMiB(*maxDownloadMiB)
	if err != nil {
		return err
	}
	cacheDirectory, cacheMaxBytes, err := hostCacheFromSettings(settings, commandLogger("update").Warn)
	if err != nil {
		return err
	}
	return runUpdate(ctx, updateOptions{
		deviceRoot:        *deviceRoot,
		tempDir:           *tempDir,
		maxDownloadSize:   maxDownloadSize,
		cacheDirectory:    cacheDirectory,
		cacheMaxBytes:     cacheMaxBytes,
		extractVideoAudio: *extractVideoAudio,
		repairMetadata:    *repairMetadata,
	})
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
	logger := logging.New(os.Stderr).WithComponent("update")
	started := time.Now()
	logger.Info("Starting update")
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
	logger.Info(fmt.Sprintf("Device access ready in %s", time.Since(deviceSetupStarted).Round(time.Millisecond)))
	refreshReport, err := reconcileDeviceWithLockContext(ctx, resolvedRoot, "", nil, true, lock)
	if err != nil {
		return fmt.Errorf("update refresh: %w", err)
	}
	refreshErr := refreshReport.FailureError()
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
	verified, err := verifyDevice(resolvedRoot)
	if err != nil {
		return fmt.Errorf("update verification: %w", err)
	}
	logger.Info("Device verification complete")
	logger.Info(fmt.Sprintf("Managed files verified: %d", verified))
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
