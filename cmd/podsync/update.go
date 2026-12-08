package main

import (
	"context"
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
	flags := newFlagSet("update", "Usage: podsync update [-device-root PATH] [-config PATH] [-staging PATH] [-max-download-mib N] [-verify-media] [-extract-video-audio]")
	deviceRoot := flags.String("device-root", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
	configPath := flags.String("config", "", "path to podsync TOML configuration (defaults to device config)")
	stagingDir := flags.String("staging", settings.Staging.Directory, "host-side staging parent directory")
	maxDownloadMiB := flags.Int64("max-download-mib", settings.Downloads.MaxSizeMiB, "maximum download size in MiB")
	verifyMedia := flags.Bool("verify-media", false, "inspect existing MP3 metadata and repair missing fields")
	extractVideoAudio := flags.Bool("extract-video-audio", false, "extract audio from video responses for audio-declared feeds")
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
		configPath:        *configPath,
		stagingDir:        *stagingDir,
		maxDownloadSize:   maxDownloadSize,
		cacheDirectory:    cacheDirectory,
		cacheMaxBytes:     cacheMaxBytes,
		extractVideoAudio: *extractVideoAudio,
		verifyMedia:       *verifyMedia,
	})
}

type updateOptions struct {
	deviceRoot        string
	configPath        string
	stagingDir        string
	maxDownloadSize   int64
	cacheDirectory    string
	cacheMaxBytes     int64
	extractVideoAudio bool
	verifyMedia       bool
	lock              *devicefs.Lock
	identity          fs.FileInfo
}

func runUpdate(ctx context.Context, options updateOptions) error {
	logger := logging.New(os.Stderr).WithComponent("update")
	started := time.Now()
	logger.Info("Starting update")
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
	refreshReport, err := reconcileDeviceWithLockContext(ctx, resolvedRoot, options.configPath, true, lock)
	if err != nil {
		return fmt.Errorf("update refresh: %w", err)
	}
	refreshErr := refreshReport.FailureError()
	if refreshErr != nil && refreshReport.Refreshed == 0 {
		return fmt.Errorf("update refresh: %w", refreshErr)
	}
	logger.Info(fmt.Sprintf("Refresh complete: %d succeeded, %d failed", refreshReport.Refreshed, len(refreshReport.Failures)))
	if refreshErr != nil {
		logger.Warn("Refresh had failures; continuing with available feed data")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := devicefs.VerifyRootIdentity(resolvedRoot, identity); err != nil {
		return fmt.Errorf("before update sync: %w", err)
	}
	if err := syncDeviceContext(ctx, syncOptions{deviceRoot: resolvedRoot, configPath: options.configPath, stagingDir: options.stagingDir, maxDownloadSize: options.maxDownloadSize, cacheDirectory: options.cacheDirectory, cacheMaxBytes: options.cacheMaxBytes, extractVideoAudio: options.extractVideoAudio, verifyMedia: options.verifyMedia, lock: lock, identity: identity}); err != nil {
		return fmt.Errorf("update sync: %w", err)
	}
	logger.Info("Sync complete")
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
	logger.Info(fmt.Sprintf("Device verification complete: %d managed files", verified))
	logger.Info(fmt.Sprintf("Update complete in %s", time.Since(started).Round(time.Millisecond)))
	if refreshErr != nil {
		return fmt.Errorf("update completed with refresh failures: %w", refreshErr)
	}
	return nil
}
