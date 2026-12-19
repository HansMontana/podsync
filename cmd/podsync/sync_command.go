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
	cacheDirectory, cacheMaxBytes, err := hostCacheFromSettings(settings, commandLogger("sync").Warn)
	if err != nil {
		return err
	}
	return syncDeviceContext(ctx, syncOptions{deviceRoot: *flags.deviceRoot, tempDir: *flags.tempDir, maxDownloadSize: maxDownloadSize, cacheDirectory: cacheDirectory, cacheMaxBytes: cacheMaxBytes, extractVideoAudio: *flags.extractVideoAudio, dryRun: *flags.dryRun, repairMetadata: *flags.repairMetadata})
}

func syncDevice(options syncOptions) error {
	return syncDeviceContext(context.Background(), options)
}
