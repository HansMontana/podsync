package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/mediaops"
	"github.com/HansMontana/podsync/internal/adapters/playlists"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

type syncOptions struct {
	deviceRoot        string
	configPath        string
	stagingDir        string
	maxDownloadSize   int64
	cacheDirectory    string
	cacheMaxBytes     int64
	extractVideoAudio bool
	dryRun            bool
	verifyMedia       bool
	lock              *devicefs.Lock
	identity          fs.FileInfo
}

func sync(ctx context.Context, args []string) error {
	settings := hostConfigFromContext(ctx)
	flags := newFlagSet("sync", "Usage: podsync sync -device-root PATH [-config PATH] [-staging PATH] [-max-download-mib N] [-dry-run] [-verify-media] [-extract-video-audio]")
	deviceRoot := flags.String("device-root", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
	configPath := flags.String("config", "", "path to podsync TOML configuration (defaults to device config)")
	stagingDir := flags.String("staging", settings.Staging.Directory, "host-side staging parent directory")
	maxDownloadMiB := flags.Int64("max-download-mib", settings.Downloads.MaxSizeMiB, "maximum download size in MiB")
	dryRun := flags.Bool("dry-run", false, "show the sync plan without downloading or changing the device")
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
	cacheDirectory, cacheMaxBytes, err := hostCacheFromSettings(settings, commandLogger("sync").Warn)
	if err != nil {
		return err
	}
	return syncDeviceContext(ctx, syncOptions{deviceRoot: *deviceRoot, configPath: *configPath, stagingDir: *stagingDir, maxDownloadSize: maxDownloadSize, cacheDirectory: cacheDirectory, cacheMaxBytes: cacheMaxBytes, extractVideoAudio: *extractVideoAudio, dryRun: *dryRun, verifyMedia: *verifyMedia})
}

func syncDevice(options syncOptions) error {
	return syncDeviceContext(context.Background(), options)
}

func syncDeviceContext(ctx context.Context, options syncOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	identity := options.identity
	if identity == nil {
		resolvedRoot, captured, err := devicefs.ResolveRootIdentity(options.deviceRoot)
		if err != nil {
			return err
		}
		options.deviceRoot = resolvedRoot
		identity = captured
	}
	deviceRoot := options.deviceRoot
	configPath := options.configPath
	stagingDir := options.stagingDir
	maxDownloadSize := options.maxDownloadSize
	dryRun := options.dryRun
	configProvided := configPath != ""
	logger := logging.New(os.Stderr).WithComponent("sync")
	logger.Info("Starting sync")
	if options.cacheMaxBytes > 0 {
		if err := validateCacheDirectory(deviceRoot, options.cacheDirectory); err != nil {
			logger.Warn("episode cache disabled: " + err.Error())
			options.cacheMaxBytes = 0
		}
	}
	layout, repository, cfg, err := openDeviceWithLock(deviceRoot, configPath, dryRun, false, options.lock)
	if err != nil {
		return err
	}
	defer repository.Close()
	current, err := repository.Load()
	if err != nil {
		return err
	}
	feedCount := len(current.Feeds)
	current, err = cfg.EnsureSources(current)
	if err != nil {
		return err
	}
	sourcesChanged := len(current.Feeds) != feedCount
	logicalIDs, err := cfg.LogicalFeedIDs(current)
	if err != nil {
		return err
	}
	managed, err := layout.LoadManagedPaths()
	if err != nil {
		return err
	}
	files := devicefs.New()
	committedTrash, hasCommittedTrash, err := layout.LoadCommittedTrashState()
	if err != nil {
		return err
	}
	pendingTrash, hasPendingTrash, err := layout.LoadPendingTrashState()
	if err != nil {
		return err
	}
	previousTrash := committedTrash
	pendingTrashSelected := false
	if hasPendingTrash && (cfg.Trash != nil || !hasCommittedTrash) {
		previousTrash = pendingTrash
		pendingTrashSelected = true
	} else if hasPendingTrash && pendingTrash.Playlist != "" {
		// With Trash disabled, retain the last playlist that actually reached the
		// device. A pending rename takes precedence only if its playlist exists.
		exists, err := existingManagedFile(deviceRoot, pendingTrash.Playlist, files)
		if err != nil {
			return err
		}
		if exists {
			previousTrash = pendingTrash
			pendingTrashSelected = true
		}
	}
	resolver := media.Resolver(logicalIDs).WithManagedPaths(current.Episodes, managed)
	_, states, warnings, err := loadPlaybackRecordsAndStates(layout, current.Episodes, resolver)
	if err != nil {
		return err
	}
	for _, warning := range warnings {
		logger.Warn(warning.Error())
	}
	selected := make(map[string]catalog.Episode)
	var playlistFiles []applicationdevice.PlaylistFile
	feedNames := make(map[int64]string, len(current.Feeds))
	for _, known := range current.Feeds {
		feedNames[known.ID] = known.Name
	}
	for _, logical := range cfg.Feeds {
		episodes, selectErr := curation.FeedForSync(cfg, current, logical.ID, states, false)
		if selectErr != nil {
			return selectErr
		}
		for _, currentEpisode := range episodes {
			selected[currentEpisode.IdentityKey()] = currentEpisode
		}
		content, generateErr := playlists.LogicalFeedWithResolver(cfg, current, logical.ID, states, resolver)
		if generateErr != nil {
			return generateErr
		}
		playlistFiles = append(playlistFiles, applicationdevice.PlaylistFile{Relative: path.Join("Playlists", playlists.Filename(logical.Title, logical.ID)+".m3u8"), Content: content})
	}
	for _, configured := range cfg.Briefings {
		plan, generateErr := curation.Build(cfg, current, configured.ID, states)
		if generateErr != nil {
			return generateErr
		}
		for _, currentEpisode := range plan.Episodes {
			selected[currentEpisode.IdentityKey()] = currentEpisode
		}
		tracks := make([]playlists.Track, len(plan.Episodes))
		for i, currentEpisode := range plan.Episodes {
			tracks[i] = playlists.Track{Episode: currentEpisode, Path: path.Join("..", resolver.RelativePathFor(currentEpisode))}
		}
		playlistFiles = append(playlistFiles, applicationdevice.PlaylistFile{Relative: path.Join("Playlists", playlists.Filename(configured.Title, configured.ID)+".m3u8"), Content: playlists.M3U(tracks)})
	}
	artistOverrides := make(map[int64]string)
	for _, logical := range cfg.Feeds {
		if logical.Artist == "" {
			continue
		}
		for feedID, logicalID := range logicalIDs {
			if logicalID == logical.ID {
				artistOverrides[feedID] = logical.Artist
			}
		}
	}
	for identity, currentEpisode := range selected {
		if artist := artistOverrides[currentEpisode.FeedID]; artist != "" {
			currentEpisode.Author = artist
			selected[identity] = currentEpisode
		}
	}
	trash, err := planTrash(deviceRoot, cfg.Trash, current, selected, previousTrash, managed, resolver, files, time.Now())
	if err != nil {
		return err
	}
	if trash.playlist != nil {
		playlistFiles = append(playlistFiles, *trash.playlist)
	}
	for _, preserved := range trash.preserve {
		for _, playlist := range playlistFiles {
			if playlist.Relative == preserved {
				return fmt.Errorf("configured playlist %q conflicts with the preserved Trash playlist", preserved)
			}
		}
	}
	pendingTagCacheUpdate, err := layout.LoadPendingTagCacheUpdate()
	if err != nil {
		return err
	}
	if stagingDir != "" {
		if err := validateStagingDirectory(layout.Root, stagingDir); err != nil {
			return err
		}
		stagingDir, err = prepareStagingDirectory(stagingDir)
		if err != nil {
			return err
		}
		defer os.RemoveAll(stagingDir)
	} else if !dryRun {
		stagingDir, err = os.MkdirTemp("", "podsync-staging-")
		if err != nil {
			return fmt.Errorf("create staging directory: %w", err)
		}
		defer os.RemoveAll(stagingDir)
	}
	episodes := make([]catalog.Episode, 0, len(selected))
	for _, currentEpisode := range selected {
		episodes = append(episodes, currentEpisode)
	}
	sort.Slice(episodes, func(i, j int) bool {
		return resolver.RelativePathFor(episodes[i]) < resolver.RelativePathFor(episodes[j])
	})
	newManaged := make([]string, 0, len(episodes)+len(playlistFiles)+len(trash.preserve))
	for _, currentEpisode := range episodes {
		newManaged = append(newManaged, resolver.RelativePathFor(currentEpisode))
	}
	for _, playlist := range playlistFiles {
		newManaged = append(newManaged, playlist.Relative)
	}
	for _, relative := range trash.preserve {
		newManaged = appendUnique(newManaged, relative)
	}
	manifest := applicationdevice.PlaylistFile{Relative: layout.ManifestRelativePath(), Content: manifestContent(newManaged)}
	playlistFiles = append(playlistFiles, manifest)
	if dryRun {
		copies := make([]applicationdevice.FileCopy, 0, len(episodes))
		for _, currentEpisode := range episodes {
			copies = append(copies, applicationdevice.FileCopy{Relative: resolver.RelativePathFor(currentEpisode)})
		}
		plan, err := files.BuildFilePlan(managed, copies, playlistFiles, trash.preserve)
		if err != nil {
			return err
		}
		logger.Info(fmt.Sprintf("Dry run selected %d episodes, writes %d playlists, retains %d Trash episodes, and deletes %d managed files", len(episodes), len(playlistFiles)-1, len(trash.audioPaths), len(plan.Deletes)))
		for _, relative := range trash.added {
			logger.Info("Dry run Trash add: " + relative)
		}
		for _, relative := range trash.retained {
			logger.Info("Dry run Trash retain: " + relative)
		}
		for _, relative := range plan.Deletes {
			logger.Info("Dry run delete: " + relative)
		}
		return nil
	}
	episodeOptions := applicationdevice.EpisodeSyncOptions{
		VerifyMedia:         options.verifyMedia,
		MediaOps:            mediaops.NewWithHostCache(maxDownloadSize, options.extractVideoAudio, options.cacheDirectory, options.cacheMaxBytes, logger.Warn),
		Files:               files,
		EpisodePaths:        resolver.Paths,
		SkippedEpisodePaths: make(map[string]string),
		PathReplacements:    make(map[string]string),
		RetainedPaths:       pathSet(trash.audioPaths),
		PreservePaths:       trash.preserve,
		VerifyDevice: func() error {
			return devicefs.VerifyRootIdentity(layout.Root, identity)
		},
	}
	if trash.enabled {
		filePlanPrepared := false
		episodeOptions.BeforeFilePlan = func() error {
			if filePlanPrepared {
				return nil
			}
			if err := devicefs.VerifyRootIdentity(layout.Root, identity); err != nil {
				return fmt.Errorf("before saving pending Trash state: %w", err)
			}
			if err := layout.SavePendingTrashState(trash.state); err != nil {
				return fmt.Errorf("save pending Trash state: %w", err)
			}
			filePlanPrepared = true
			return nil
		}
	}
	if configProvided {
		filePlanPrepared := false
		episodeOptions.BeforeFinalFilePlan = func() error {
			if filePlanPrepared {
				return nil
			}
			if err := devicefs.VerifyRootIdentity(layout.Root, identity); err != nil {
				return fmt.Errorf("before saving pending sync config: %w", err)
			}
			if err := tomlconfig.Save(layout.PendingSyncConfigPath(), cfg); err != nil {
				return fmt.Errorf("save pending sync config: %w", err)
			}
			filePlanPrepared = true
			return nil
		}
	}
	if cfg.Integrations.Rockbox.TagCacheUpdateMarker {
		episodeOptions.BeforeMediaMutation = layout.SavePendingTagCacheUpdate
	}
	result, err := applicationdevice.EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(ctx, mediaDownloadHTTPClient(httpClientFromContext(ctx)), stagingDir, layout.Root, episodes, playlistFiles, managed, feedNames, resolver, episodeOptions, func(completed, total int, current catalog.Episode, reused bool) {
		if logProgress(completed, total) {
			logger.Info(fmt.Sprintf("Prepared episodes: %d/%d", completed, total))
		}
	}, func(progress applicationdevice.FileProgress) {
		switch progress.Phase {
		case "copy":
			if logProgress(progress.Completed, progress.Total) {
				logger.Info(fmt.Sprintf("Copied files: %d/%d", progress.Completed, progress.Total))
			}
		case "playlist":
			if logProgress(progress.Completed, progress.Total) {
				logger.Info(fmt.Sprintf("Wrote playlists: %d/%d", progress.Completed, progress.Total))
			}
		case "delete":
			if logProgress(progress.Completed, progress.Total) {
				logger.Info(fmt.Sprintf("Removed managed files: %d/%d", progress.Completed, progress.Total))
			}
		}
	}, func(message string) {
		logger.Warn(message)
	})
	if err != nil {
		return err
	}
	if err := devicefs.VerifyRootIdentity(layout.Root, identity); err != nil {
		return fmt.Errorf("before persisting sync state: %w", err)
	}
	if sourcesChanged {
		if err := repository.Save(current); err != nil {
			return fmt.Errorf("save configured sources: %w", err)
		}
	}
	if configProvided {
		if err := devicefs.VerifyRootIdentity(layout.Root, identity); err != nil {
			return fmt.Errorf("before installing sync config: %w", err)
		}
		if err := tomlconfig.Save(layout.ConfigPath(), cfg); err != nil {
			return fmt.Errorf("save device config: %w", err)
		}
		if err := layout.ClearPendingSyncConfig(); err != nil {
			return fmt.Errorf("clear pending sync config: %w", err)
		}
	}
	if trash.enabled {
		if err := devicefs.VerifyRootIdentity(layout.Root, identity); err != nil {
			return fmt.Errorf("before committing Trash state: %w", err)
		}
		committedTrash := trash.state
		committedTrash.PendingDeletes = nil
		if err := layout.SaveTrashState(committedTrash); err != nil {
			return fmt.Errorf("save Trash state: %w", err)
		}
		if err := layout.ClearPendingTrashState(); err != nil {
			return fmt.Errorf("clear pending Trash state: %w", err)
		}
	} else if hasPendingTrash {
		if !hasCommittedTrash || pendingTrashSelected {
			if err := devicefs.VerifyRootIdentity(layout.Root, identity); err != nil {
				return fmt.Errorf("before committing preserved Trash state: %w", err)
			}
			preservedTrash := previousTrash
			preservedTrash.PendingDeletes = nil
			if err := layout.SaveTrashState(preservedTrash); err != nil {
				return fmt.Errorf("save preserved Trash state: %w", err)
			}
		}
		if err := devicefs.VerifyRootIdentity(layout.Root, identity); err != nil {
			return fmt.Errorf("before clearing abandoned pending Trash state: %w", err)
		}
		if err := layout.ClearPendingTrashState(); err != nil {
			return fmt.Errorf("clear abandoned pending Trash state: %w", err)
		}
	}
	tagCacheUpdateRequested := cfg.Integrations.Rockbox.TagCacheUpdateMarker && (result.MediaChanged || pendingTagCacheUpdate)
	if err := maybeRequestRockboxTagCacheUpdate(layout, cfg.Integrations.Rockbox.TagCacheUpdateMarker, result.MediaChanged, pendingTagCacheUpdate); err != nil {
		logger.Warn(err.Error())
	} else if tagCacheUpdateRequested {
		logger.Info("Requested Rockbox TagCache update")
	} else if cfg.Integrations.Rockbox.TagCacheUpdateMarker {
		logger.Info("Rockbox TagCache update skipped: no media changes")
	}
	logger.Info(fmt.Sprintf("Sync complete: %d episodes, %d playlists", len(episodes), len(playlistFiles)-1))
	return nil
}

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

func prepareStagingDirectory(parent string) (string, error) {
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("create staging parent: %w", err)
	}
	runDir, err := os.MkdirTemp(parent, "podsync-run-")
	if err != nil {
		return "", fmt.Errorf("create run staging directory: %w", err)
	}
	return runDir, nil
}

func logProgress(completed, total int) bool {
	return completed == 1 || completed == total || completed%50 == 0
}
