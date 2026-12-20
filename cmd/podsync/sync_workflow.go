package main

import (
	"context"
	"fmt"
	"os"
	"path"
	"sort"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/mediaops"
	"github.com/HansMontana/podsync/internal/adapters/playlists"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func syncDeviceContext(ctx context.Context, options syncOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	progressState := updateProgressFromContext(ctx)
	if progressState != nil {
		progressState.SetStage("Discovering device")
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
	if progressState != nil {
		progressState.SetDeviceReady(deviceRoot)
		progressState.SetStage("Opening device catalog")
	}
	tempDir := options.tempDir
	maxDownloadSize := options.maxDownloadSize
	dryRun := options.dryRun
	logger := commandLogger("sync")
	logger.Info("Starting sync")
	if options.cacheMaxBytes > 0 {
		if err := validateCacheDirectory(deviceRoot, options.cacheDirectory); err != nil {
			logger.Warn("episode cache disabled: " + err.Error())
			if progressState != nil {
				progressState.AddWarning("episode cache disabled: " + err.Error())
			}
			options.cacheMaxBytes = 0
		}
	}
	logger.Info("Opening sync device state")
	openStarted := time.Now()
	layout, repository, cfg, err := openDeviceWithLock(deviceRoot, "", nil, dryRun, false, options.lock)
	if err != nil {
		return err
	}
	defer repository.Close()
	if progressState != nil {
		progressState.SetDeviceConfigReady()
	}
	logger.Info(fmt.Sprintf("Sync device state opened in %s", time.Since(openStarted).Round(time.Millisecond)))
	stateLoadStarted := time.Now()
	current, err := repository.Load()
	if err != nil {
		return err
	}
	if progressState != nil {
		progressState.SetStage("Loading Rockbox playback state")
	}
	if options.refreshHadFailures && len(current.Episodes) == 0 {
		logger.Warn("No persisted episodes are available after feed failures; preserving existing media and playlists")
		if progressState != nil {
			progressState.AddWarning("No persisted episodes are available after feed failures; preserving existing media and playlists")
		}
		return partialCompletion(fmt.Errorf("sync deferred because the failed feeds have no persisted episode catalog"))
	}
	logger.Info(fmt.Sprintf("Loaded device catalog in %s", time.Since(stateLoadStarted).Round(time.Millisecond)))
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
		if progressState != nil {
			progressState.AddWarning(warning.Error())
		}
	}
	if progressState != nil {
		progressState.SetPlaybackReady()
		progressState.SetStage("Selecting episodes and playlists")
	}
	selected := make(map[string]catalog.Episode)
	var playlistFiles []applicationdevice.PlaylistFile
	var fallbackPlans []playlistFallbackPlan
	managedSet := pathSet(managed)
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
		playlistRelative := path.Join("Playlists", playlists.Filename(logical.Title, logical.ID)+".m3u8")
		playlistFiles = append(playlistFiles, applicationdevice.PlaylistFile{Relative: playlistRelative, Content: content})
		previous, previousErr := previousPlaylistPaths(deviceRoot, playlistRelative, managedSet, files)
		if previousErr != nil {
			return previousErr
		}
		fallbackPlan, selectErr := makeLogicalPlaylistFallbackPlan(cfg, current, logical, states, playlistRelative, previous, resolver, managedSet)
		if selectErr != nil {
			return selectErr
		}
		fallbackPlans = append(fallbackPlans, fallbackPlan)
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
		playlistRelative := path.Join("Playlists", playlists.Filename(configured.Title, configured.ID)+".m3u8")
		playlistFiles = append(playlistFiles, applicationdevice.PlaylistFile{Relative: playlistRelative, Content: playlists.M3U(tracks)})
		previous, previousErr := previousPlaylistPaths(deviceRoot, playlistRelative, managedSet, files)
		if previousErr != nil {
			return previousErr
		}
		fallbackPlan, selectErr := makeBriefingPlaylistFallbackPlan(cfg, current, configured, states, playlistRelative, previous, resolver, managedSet)
		if selectErr != nil {
			return selectErr
		}
		fallbackPlans = append(fallbackPlans, fallbackPlan)
	}
	playlistFiles, protectedPaths, preservedBriefings, err := preserveUnavailableFeedPlaylists(deviceRoot, cfg, current, options.failedFeedIDs, managed, files, fallbackPlans, resolver, playlistFiles)
	if err != nil {
		return err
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
	managedForTrash := filterPaths(managed, pathSet(protectedPaths))
	trash, err := planTrash(deviceRoot, cfg.Trash, current, selected, previousTrash, managedForTrash, resolver, files, time.Now())
	if err != nil {
		return err
	}
	removeFallbacksFromTrash(&trash, protectedPaths, playlistFiles)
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
	if tempDir != "" {
		if err := validateTempDirectory(layout.Root, tempDir); err != nil {
			return err
		}
		tempDir, err = prepareTempDirectory(tempDir)
		if err != nil {
			return err
		}
		defer os.RemoveAll(tempDir)
	} else if !dryRun {
		tempParent := os.TempDir()
		if err := validateTempDirectory(layout.Root, tempParent); err != nil {
			return err
		}
		tempDir, err = os.MkdirTemp(tempParent, "podsync-temp-")
		if err != nil {
			return fmt.Errorf("create temporary directory: %w", err)
		}
		defer os.RemoveAll(tempDir)
	}
	episodes := make([]catalog.Episode, 0, len(selected))
	for _, currentEpisode := range selected {
		episodes = append(episodes, currentEpisode)
	}
	sort.Slice(episodes, func(i, j int) bool {
		return resolver.RelativePathFor(episodes[i]) < resolver.RelativePathFor(episodes[j])
	})
	logger.Info(fmt.Sprintf("Selected episodes: %d", len(episodes)))
	if progressState != nil {
		progressState.SetSelected(len(episodes))
	}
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
	for _, relative := range protectedPaths {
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
		logger.Info("Dry run summary")
		logger.Info(fmt.Sprintf("Episodes selected: %d", len(episodes)))
		logger.Info(fmt.Sprintf("Playlists to write: %d", len(playlistFiles)-1))
		logger.Info(fmt.Sprintf("Trash episodes retained: %d", len(trash.audioPaths)))
		logger.Info(fmt.Sprintf("Managed files to delete: %d", len(plan.Deletes)))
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
	preparationReport := newSyncPreparationReport(logger, len(episodes), feedNames, options.repairMetadata)
	if progressState != nil {
		progressState.SetStage("Preparing media")
	}
	retainedPaths := pathSet(trash.audioPaths)
	for _, relative := range protectedPaths {
		retainedPaths[relative] = struct{}{}
	}
	preservePaths := append([]string(nil), trash.preserve...)
	for _, relative := range protectedPaths {
		preservePaths = appendUnique(preservePaths, relative)
	}
	episodeOptions := applicationdevice.EpisodeSyncOptions{
		VerifyMedia: options.repairMetadata,
		ReportPreparation: func(event applicationdevice.PreparationEvent) {
			preparationReport.Handle(event)
			if progressState != nil {
				progressState.HandlePreparation(event, feedNames)
			}
		},
		MediaOps: mediaops.NewWithHostCache(maxDownloadSize, options.extractVideoAudio, options.cacheDirectory, options.cacheMaxBytes, func(message string) {
			logger.Warn(message)
			if progressState != nil {
				progressState.AddWarning(message)
			}
		}),
		Files:               files,
		EpisodePaths:        resolver.Paths,
		SkippedEpisodePaths: make(map[string]string),
		PathReplacements:    make(map[string]string),
		RetainedPaths:       retainedPaths,
		PreservePaths:       preservePaths,
		PreservePlaylists:   preservedBriefings,
		VerifyDevice: func() error {
			return devicefs.VerifyRootIdentity(layout.Root, identity)
		},
	}
	fallbackPreserved := 0
	episodeOptions.PartialPlan = func(unavailable map[string]catalog.Episode, episodePaths map[string]string, planned []applicationdevice.PlaylistFile) (applicationdevice.PartialPlanResult, error) {
		updated, fallbackPaths, err := addPreviouslyListedFallbacks(layout.Root, files, resolver, episodePaths, fallbackPlans, unavailable, planned)
		if err != nil {
			return applicationdevice.PartialPlanResult{}, err
		}
		if len(fallbackPaths) == 0 {
			return applicationdevice.PartialPlanResult{Playlists: updated}, nil
		}
		fallbackPreserved += len(fallbackPaths)
		for index := range updated {
			if updated[index].Relative == layout.ManifestRelativePath() {
				updated[index].Content = appendManagedFallbackPaths(updated[index].Content, fallbackPaths)
			}
		}
		removeFallbacksFromTrash(&trash, fallbackPaths, updated)
		if err := savePendingTrashAfterFallback(layout, trash, episodeOptions.VerifyDevice); err != nil {
			return applicationdevice.PartialPlanResult{}, err
		}
		return applicationdevice.PartialPlanResult{Playlists: updated, FallbackPaths: fallbackPaths}, nil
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
	if cfg.Integrations.Rockbox.TagCacheUpdateMarker {
		episodeOptions.BeforeMediaMutation = layout.SavePendingTagCacheUpdate
	}
	fileProgress := newSyncFileProgressLogger(logger)
	playlistWrites := 0
	if progressState != nil {
		progressState.SetStage("Applying media to the iPod")
	}
	result, err := applicationdevice.SyncEpisodes(ctx, mediaDownloadHTTPClient(httpClientFromContext(ctx)), tempDir, layout.Root, episodes, playlistFiles, managed, feedNames, resolver, episodeOptions, nil, func(event applicationdevice.FileProgress) {
		if event.Phase == "playlist" && !event.Started && event.Err == nil && event.Completed > 0 {
			playlistWrites++
		}
		fileProgress.Handle(event)
		if progressState != nil {
			progressState.HandleFile(event)
		}
	}, func(message string) {
		logger.Warn(message)
		if progressState != nil {
			progressState.AddWarning(message)
		}
	})
	preparationReport.RecordEpisodeSyncResult(result, err == nil)
	if progressState != nil {
		progressState.RecordEpisodeSyncResult(result, err == nil)
	}
	preparationReport.Finish(err)
	if err != nil {
		return err
	}
	if progressState != nil {
		progressState.CompleteSyncResult(result)
		progressState.SetStage("Persisting device state")
		progressState.SetDeviceStateState("saving")
	}
	if err := devicefs.VerifyRootIdentity(layout.Root, identity); err != nil {
		return fmt.Errorf("before persisting sync state: %w", err)
	}
	if sourcesChanged {
		if err := repository.Save(current); err != nil {
			return fmt.Errorf("save configured sources: %w", err)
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
	if progressState != nil {
		progressState.SetDeviceStateState("saved")
	}
	tagCacheUpdateRequested := cfg.Integrations.Rockbox.TagCacheUpdateMarker && (result.MediaChanged || pendingTagCacheUpdate)
	if progressState != nil && tagCacheUpdateRequested {
		progressState.SetStage("Requesting Rockbox TagCache update")
		progressState.SetTagCacheState("requesting")
	}
	if err := maybeRequestRockboxTagCacheUpdate(layout, cfg.Integrations.Rockbox.TagCacheUpdateMarker, result.MediaChanged, pendingTagCacheUpdate); err != nil {
		logger.Warn(err.Error())
		if progressState != nil {
			progressState.AddWarning(err.Error())
			progressState.SetTagCacheState("failed")
		}
	} else if tagCacheUpdateRequested {
		logger.Info("Requested Rockbox TagCache update")
		if progressState != nil {
			progressState.SetTagCacheState("requested")
		}
	} else if cfg.Integrations.Rockbox.TagCacheUpdateMarker {
		logger.Info("TagCache update skipped")
		logger.Info("No media changes")
		if progressState != nil {
			progressState.SetTagCacheState("not needed")
		}
	} else if progressState != nil {
		progressState.SetTagCacheState("not configured")
	}
	partialErr := result.FailureError()
	if partialErr != nil {
		logger.Warn("Sync finalized with episode-local failures")
	} else {
		logger.Info("Sync complete")
	}
	logger.Info(fmt.Sprintf("Episodes selected: %d", result.Selected))
	logger.Info(fmt.Sprintf("Episodes prepared: %d", result.Prepared))
	logger.Info(fmt.Sprintf("Episode files transferred: %d", result.Transferred))
	logger.Info(fmt.Sprintf("Existing media preserved: %d", result.Preserved))
	logger.Info(fmt.Sprintf("Prior playlist entries preserved: %d", fallbackPreserved))
	logger.Info(fmt.Sprintf("Media retained for feeds without catalog episodes: %d", len(protectedPaths)))
	logger.Info(fmt.Sprintf("Episodes unavailable: %d", result.Skipped-result.Preserved))
	logger.Info(fmt.Sprintf("Playlists written: %d", playlistWrites))
	if partialErr != nil {
		return partialCompletion(partialErr)
	}
	return nil
}
