package main

import (
	"context"
	"io/fs"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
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
	settings := hostConfigFromContext(ctx)
	flags := newFlagSet("sync", "Usage: podsync sync [-d, --device-root PATH] [-T, --temp-dir PATH] [-m, --max-download-mib N] [-n, --dry-run, --no-action] [-r, --repair-metadata] [-e, --extract-video-audio]")
	deviceRoot := flags.StringOption("device-root", "d", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
	tempDir := flags.StringOption("temp-dir", "T", settings.Temp.Directory, "host-side temporary directory parent")
	maxDownloadMiB := flags.Int64Option("max-download-mib", "m", settings.Downloads.MaxSizeMiB, "maximum download size in MiB")
	dryRun := flags.BoolOption("dry-run", "n", false, "show the sync plan without downloading or changing the device")
	flags.AddAlias("no-action", "dry-run")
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
	cacheDirectory, cacheMaxBytes, err := hostCacheFromSettings(settings, commandLogger("sync").Warn)
	if err != nil {
		return err
	}
	return syncDeviceContext(ctx, syncOptions{deviceRoot: *deviceRoot, tempDir: *tempDir, maxDownloadSize: maxDownloadSize, cacheDirectory: cacheDirectory, cacheMaxBytes: cacheMaxBytes, extractVideoAudio: *extractVideoAudio, dryRun: *dryRun, repairMetadata: *repairMetadata})
}

func syncDevice(options syncOptions) error {
	return syncDeviceContext(context.Background(), options)
}
