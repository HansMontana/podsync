package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

type ProgressFunc func(completed, total int, current catalog.Episode, reused bool)
type WarningFunc func(message string)

type EpisodeSyncOptions struct {
	VerifyMedia         bool
	ReportPreparation   PreparationReporter
	VerifyDevice        func() error
	BeforeMediaMutation func() error
	MediaOps            MediaOperations
	Files               DeviceFiles
	EpisodePaths        map[string]string
	SkippedEpisodePaths map[string]string
	PathReplacements    map[string]string
	RetainedPaths       map[string]struct{}
	PreservePaths       []string
	BeforeFilePlan      func() error // Runs before each batch applies its device file plan.
	BeforeFinalFilePlan func() error // Runs once before the complete playlists and deletions are applied.
}

const (
	chunkTargetBytes  = int64(5 * 1024 * 1024 * 1024)
	chunkEpisodeLimit = 200
)

// Episodes compares all selected media, prepares required episodes in bounded
// host-side batches, then applies the complete device file plan. Device
// deletions happen only after all preparation and device writes succeed.
func Episodes(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, resolver PathResolver, options EpisodeSyncOptions) error {
	return EpisodesWithResolverAndProgressAndWarnings(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, nil, resolver, options, nil, nil, nil)
}

func EpisodesWithProgress(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc) error {
	return EpisodesWithResolverAndProgressAndWarnings(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, options, progress, fileProgress, nil)
}

// EpisodesWithProgressAndWarnings continues past unreadable existing device
// files, warning the caller when it must retain or replace one.
func EpisodesWithProgressAndWarnings(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) error {
	return EpisodesWithResolverAndProgressAndWarnings(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, options, progress, fileProgress, warning)
}

func EpisodesWithResolverAndProgressAndWarnings(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) error {
	return EpisodesWithResolverAndProgressAndWarningsWithOptions(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, options, progress, fileProgress, warning)
}

func EpisodesWithResolverAndProgressAndWarningsWithOptions(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) error {
	_, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, options, progress, fileProgress, warning)
	return err
}

func EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) (EpisodeSyncResult, error) {
	if options.MediaOps == nil {
		return EpisodeSyncResult{}, fmt.Errorf("media operations are required")
	}
	if options.Files == nil {
		return EpisodeSyncResult{}, fmt.Errorf("device files are required")
	}
	if options.EpisodePaths == nil {
		options.EpisodePaths = make(map[string]string)
	}
	if options.SkippedEpisodePaths == nil {
		options.SkippedEpisodePaths = make(map[string]string)
	}
	if options.PathReplacements == nil {
		options.PathReplacements = make(map[string]string)
	}
	if options.RetainedPaths == nil {
		options.RetainedPaths = make(map[string]struct{})
	}
	if err := ctx.Err(); err != nil {
		return EpisodeSyncResult{}, err
	}
	signatures, err := options.Files.LoadMediaSignatures(deviceRoot)
	if err != nil {
		return EpisodeSyncResult{}, fmt.Errorf("load media signatures: %w", err)
	}
	preparationProgress := newPreparationProgress(len(episodes), resolver, progress)
	plan, err := planEpisodePreparation(ctx, deviceRoot, episodes, resolver, signatures, options, warning)
	if err != nil {
		return EpisodeSyncResult{}, fmt.Errorf("compare selected episodes: %w", err)
	}
	pending, err := options.Files.LoadPendingManagedPaths(deviceRoot)
	if err != nil {
		return EpisodeSyncResult{}, fmt.Errorf("load pending episode ownership: %w", err)
	}
	pendingActive := len(pending) > 0
	pendingPaths := appendUniquePaths(pending, pendingManagedPaths(episodes, playlists, resolver, options.PreservePaths))
	if len(pendingPaths) > 0 {
		if err := ctx.Err(); err != nil {
			return EpisodeSyncResult{}, err
		}
		if err := options.Files.SavePendingManagedPaths(deviceRoot, pendingPaths); err != nil {
			return EpisodeSyncResult{}, fmt.Errorf("save pending episode ownership: %w", err)
		}
		pendingActive = true
	}
	reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationStarted, Total: len(episodes)})
	mediaChanged := false
	skipped := make(map[string]struct{})
	for index, chunk := range plan.chunks {
		batchNumber := 0
		if len(plan.chunks) > 1 {
			batchNumber = index + 1
		}
		changed, err := syncEpisodeBatch(ctx, client, stagingDir, deviceRoot, chunk, nil, nil, feedNames, resolver, options, skipped, preparationProgress, fileProgress, warning, false, batchNumber)
		if err != nil {
			return EpisodeSyncResult{MediaChanged: mediaChanged || changed}, fmt.Errorf("apply episode chunk: %w", err)
		}
		mediaChanged = mediaChanged || changed
	}
	revalidationStarted := time.Now()
	if plan.summary.OnDevice > 0 {
		reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationRevalidationStarted, Total: plan.summary.OnDevice})
	}
	late, err := revalidateDeviceReuse(ctx, deviceRoot, plan.episodes, resolver, signatures, options, warning)
	if err != nil {
		return EpisodeSyncResult{MediaChanged: mediaChanged}, err
	}
	if plan.summary.OnDevice > 0 {
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationRevalidationCompleted, Total: plan.summary.OnDevice,
			Duration: time.Since(revalidationStarted),
		})
	}
	lateChunks := episodePreparationChunks(late)
	for index, chunk := range lateChunks {
		batchNumber := 0
		if len(plan.chunks)+len(lateChunks) > 1 {
			batchNumber = len(plan.chunks) + index + 1
		}
		changed, err := syncEpisodeBatch(ctx, client, stagingDir, deviceRoot, chunk, nil, nil, feedNames, resolver, options, skipped, preparationProgress, fileProgress, warning, false, batchNumber)
		if err != nil {
			return EpisodeSyncResult{MediaChanged: mediaChanged || changed}, fmt.Errorf("apply revalidated episode chunk: %w", err)
		}
		mediaChanged = mediaChanged || changed
	}
	changed, err := syncEpisodeBatch(ctx, client, stagingDir, deviceRoot, plan.episodes, playlists, managed, feedNames, resolver, options, skipped, preparationProgress, fileProgress, warning, true, 0)
	if err != nil {
		return EpisodeSyncResult{MediaChanged: mediaChanged || changed}, err
	}
	mediaChanged = mediaChanged || changed
	if pendingActive {
		if err := options.Files.ClearPendingManagedPaths(deviceRoot); err != nil {
			return EpisodeSyncResult{MediaChanged: mediaChanged}, fmt.Errorf("clear pending episode ownership: %w", err)
		}
	}
	if err := saveEpisodeSignatures(deviceRoot, episodes, signatures, options, resolver); err != nil {
		return EpisodeSyncResult{MediaChanged: mediaChanged}, err
	}
	return EpisodeSyncResult{MediaChanged: mediaChanged}, nil
}

func syncEpisodeBatch(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, items []*episodePreparation, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, skipped map[string]struct{}, progress *preparationProgress, fileProgress FileProgressFunc, warning WarningFunc, final bool, batchNumber int) (bool, error) {
	var copies []FileCopy
	var keep []string
	var staged []string
	episodes := make([]catalog.Episode, len(items))
	for i, item := range items {
		episodes[i] = item.episode
	}
	defer func() {
		for _, path := range staged {
			_ = os.Remove(path)
		}
	}()

	reportPrepared := func(item *episodePreparation, action PreparationAction, source deviceport.MediaSource, reused bool) {
		item.state = episodeReady
		completed := progress.Report(0, 0, item.episode, reused)
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationEpisodeReady, Completed: completed, Total: progress.total,
			Episode: item.episode, Action: action, Source: source,
		})
	}
	reportSkipped := func(item *episodePreparation, source deviceport.MediaSource) {
		item.state = episodeSkipped
		skipped[item.relative] = struct{}{}
		options.SkippedEpisodePaths[item.episode.IdentityKey()] = item.relative
		completed := progress.Report(0, 0, item.episode, false)
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationEpisodeSkipped, Completed: completed, Total: progress.total,
			Episode: item.episode, Action: PreparationSkipped, Source: source,
		})
	}
	reportFailed := func(item *episodePreparation, err error) {
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationEpisodeFailed, Completed: progress.completed, Total: progress.total,
			Episode: item.episode, Action: PreparationFailed, Err: err,
		})
	}
	completeAcquisition := func(item *episodePreparation, candidate *deviceport.CachedMediaCandidate, retainExistingOnFailure bool) error {
		current := item.episode
		if item.existingReadError != nil {
			warn(warning, fmt.Sprintf("unreadable existing episode %q: %v; redownloading", current.Title, item.existingReadError))
		}
		downloaded, unsupported, err := options.MediaOps.AcquireEpisode(ctx, client, current, stagingDir, candidate)
		source := downloaded.Source
		if err == nil && source == "" {
			source = deviceport.MediaSourceNetwork
		}
		if source != "" {
			reportPreparation(options.ReportPreparation, PreparationEvent{
				Stage: PreparationAcquired, Episode: current, Action: item.action, Source: source,
			})
		}
		if err != nil {
			if ctx.Err() != nil {
				reportFailed(item, ctx.Err())
				return ctx.Err()
			}
			if retainExistingOnFailure {
				keep = append(keep, item.relative)
				warn(warning, fmt.Sprintf("could not redownload %q: %v; keeping existing file", current.Title, err))
				reportSkipped(item, downloaded.Source)
				return nil
			}
			if unsupported {
				warn(warning, fmt.Sprintf("skipping %q: %v", current.Title, err))
				reportSkipped(item, downloaded.Source)
				return nil
			}
			reportFailed(item, err)
			return fmt.Errorf("stage episode %q: %w", current.Title, err)
		}
		staged = append(staged, downloaded.Path)
		target, err := downloadedPath(resolver, current, downloaded)
		if err != nil {
			reportFailed(item, err)
			return err
		}
		if isMP3(current, target) {
			if _, metadataErr := options.MediaOps.NormalizeMP3(downloaded.Path, feedNames[current.FeedID], current); metadataErr != nil {
				reportFailed(item, metadataErr)
				return fmt.Errorf("normalize metadata for %q: %w", current.Title, metadataErr)
			}
		}
		recordDownloadedPath(options, resolver, current, item.relative, target)
		copies = append(copies, FileCopy{Source: downloaded.Path, Relative: target})
		item.actualRelative = target
		actualAction := PreparationDownload
		if source == deviceport.MediaSourceCache {
			actualAction = PreparationCache
		}
		reportPrepared(item, actualAction, source, false)
		return nil
	}

	for _, item := range items {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		default:
		}
		current := item.episode
		relative := item.relative
		if item.state == episodeSkipped {
			continue
		}
		if item.state == episodeReady {
			keep = append(keep, item.actualRelative)
			continue
		}
		if item.action == PreparationOnDevice {
			if !final {
				return false, fmt.Errorf("device episode %q was included in a media batch", current.Title)
			}
			item.actualRelative = relative
			keep = append(keep, relative)
			reportPrepared(item, PreparationOnDevice, "", true)
			continue
		}
		if item.action == PreparationRepair {
			var stagedPath string
			stageErr := retryExistingRead(ctx, func() error {
				var err error
				stagedPath, err = stageExisting(deviceRoot, relative, stagingDir, options.Files)
				return err
			})
			if stageErr != nil {
				if errors.Is(stageErr, context.Canceled) || errors.Is(stageErr, context.DeadlineExceeded) {
					reportFailed(item, stageErr)
					return false, stageErr
				}
				var readErr *existingReadError
				if !errors.As(stageErr, &readErr) {
					reportFailed(item, stageErr)
					return false, fmt.Errorf("stage existing episode %q: %w", current.Title, stageErr)
				}
				warn(warning, fmt.Sprintf("unreadable existing episode %q: %v; redownloading", current.Title, readErr))
				candidate, found, probeErr := options.MediaOps.ProbeCache(ctx, current)
				if probeErr != nil && ctx.Err() != nil {
					return false, ctx.Err()
				}
				if probeErr != nil {
					warn(warning, fmt.Sprintf("episode cache unavailable for %q: %v; downloading fresh", current.Title, probeErr))
				}
				var candidatePointer *deviceport.CachedMediaCandidate
				if found && probeErr == nil {
					candidatePointer = &candidate
					item.action = PreparationCache
				} else {
					item.action = PreparationDownload
				}
				reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationReclassified, Episode: current, Action: item.action})
				if err := completeAcquisition(item, candidatePointer, true); err != nil {
					return false, err
				}
				continue
			}
			staged = append(staged, stagedPath)
			changed, metadataErr := options.MediaOps.NormalizeMP3(stagedPath, feedNames[current.FeedID], current)
			if metadataErr != nil {
				reportFailed(item, metadataErr)
				return false, fmt.Errorf("normalize metadata for %q: %w", current.Title, metadataErr)
			}
			item.actualRelative = relative
			if changed {
				copies = append(copies, FileCopy{Source: stagedPath, Relative: relative})
				reportPrepared(item, PreparationRepair, "", false)
			} else {
				keep = append(keep, relative)
				reportPrepared(item, PreparationOnDevice, "", true)
			}
			continue
		}
		if item.action != PreparationCache && item.action != PreparationDownload {
			return false, fmt.Errorf("episode %q has an unknown preparation action %q", current.Title, item.action)
		}
		var candidate *deviceport.CachedMediaCandidate
		if item.action == PreparationCache {
			candidate = item.cacheCandidate
		}
		if err := completeAcquisition(item, candidate, item.fallbackExisting); err != nil {
			return false, err
		}
	}

	retained, err := managedPathsForSkippedEpisodes(deviceRoot, managed, skipped, options.Files)
	if err != nil {
		return false, fmt.Errorf("retain previously managed episodes: %w", err)
	}
	for _, relative := range retained {
		options.RetainedPaths[relative] = struct{}{}
	}
	if managed != nil || playlists != nil {
		reconcileSkippedEpisodePaths(options, skipped, retained)
	}
	keep = appendUniquePaths(keep, retained)
	planPlaylists := filterSkippedPlaylists(playlists, skipped, retained, options.PathReplacements)
	if len(copies) > 0 {
		pending, err := options.Files.LoadPendingManagedPaths(deviceRoot)
		if err != nil {
			return false, fmt.Errorf("load pending output ownership: %w", err)
		}
		for _, copy := range copies {
			pending = appendUniquePaths(pending, []string{copy.Relative})
		}
		if err := options.Files.SavePendingManagedPaths(deviceRoot, pending); err != nil {
			return false, fmt.Errorf("save pending output ownership: %w", err)
		}
	}
	keep = appendUniquePaths(keep, options.PreservePaths)
	plan, err := options.Files.BuildFilePlan(managed, copies, planPlaylists, keep)
	if err != nil {
		return false, fmt.Errorf("build episode sync plan with preserved paths: %w", err)
	}
	if options.VerifyDevice != nil {
		if err := options.VerifyDevice(); err != nil {
			return false, fmt.Errorf("verify device before file application: %w", err)
		}
		plan.VerifyDevice = options.VerifyDevice
	}
	if options.BeforeFilePlan != nil {
		if err := options.BeforeFilePlan(); err != nil {
			return false, fmt.Errorf("prepare file plan: %w", err)
		}
	}
	if (managed != nil || playlists != nil) && options.BeforeFinalFilePlan != nil {
		if err := options.BeforeFinalFilePlan(); err != nil {
			return false, fmt.Errorf("prepare final file plan: %w", err)
		}
	}
	if err := prepareMediaMutation(plan, options); err != nil {
		return false, err
	}
	batchProgress := fileProgress
	if fileProgress != nil {
		reportProgress := fileProgress
		batchProgress = func(current FileProgress) {
			current.Batch = batchNumber
			reportProgress(current)
		}
	}
	if err := options.Files.ApplyFilePlan(ctx, deviceRoot, plan, batchProgress); err != nil {
		return false, fmt.Errorf("apply episode sync plan: %w", err)
	}
	return mediaChanged(plan), nil
}

func warn(warning WarningFunc, message string) {
	if warning != nil {
		warning(message)
	}
}

func inspectReusableFile(deviceRoot, relative, sourceRelative string, current catalog.Episode, signatures map[string]string, files DeviceFiles) (bool, int64, error) {
	path, err := files.SafeDevicePath(deviceRoot, relative, false)
	if err != nil {
		return false, 0, err
	}
	fileInfo, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	if !fileInfo.Mode().IsRegular() || fileInfo.Size() == 0 {
		return false, 0, nil
	}
	if signature, exists := signatures[relative]; exists {
		return signature == mediaSignature(current), fileInfo.Size(), nil
	}
	if relative != sourceRelative {
		return false, fileInfo.Size(), nil
	}
	if !isMP3(current, relative) && current.Enclosure.Length > 0 && fileInfo.Size() != current.Enclosure.Length {
		return false, fileInfo.Size(), nil
	}
	return true, fileInfo.Size(), nil
}
