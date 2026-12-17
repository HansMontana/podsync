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
	PreservePlaylists   []PlaylistFile
	BeforeFilePlan      func() error // Runs before each batch applies its device file plan.
	BeforeFinalFilePlan func() error // Runs once before the complete playlists and deletions are applied.
	PartialPlan         func(map[string]catalog.Episode, []PlaylistFile, []string) ([]PlaylistFile, []string, error)
}

const (
	chunkTargetBytes  = int64(3 * 1024 * 1024 * 1024)
	chunkEpisodeLimit = 100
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
	result, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, options, progress, fileProgress, warning)
	if err != nil {
		return err
	}
	return result.FailureError()
}

func EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) (EpisodeSyncResult, error) {
	result := EpisodeSyncResult{Selected: len(episodes)}
	if options.MediaOps == nil {
		return result, fmt.Errorf("media operations are required")
	}
	if options.Files == nil {
		return result, fmt.Errorf("device files are required")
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
		return result, err
	}
	signatures, err := options.Files.LoadMediaSignatures(deviceRoot)
	if err != nil {
		return result, fmt.Errorf("load media signatures: %w", err)
	}
	preparationProgress := newPreparationProgress(len(episodes), resolver, progress)
	plan, err := planEpisodePreparation(ctx, deviceRoot, episodes, resolver, signatures, options, warning)
	if err != nil {
		return result, fmt.Errorf("compare selected episodes: %w", err)
	}
	defer releaseCacheCandidates(options.MediaOps, plan.episodes)
	pending, err := options.Files.LoadPendingManagedPaths(deviceRoot)
	if err != nil {
		return result, fmt.Errorf("load pending episode ownership: %w", err)
	}
	pendingActive := len(pending) > 0
	pendingPaths := appendUniquePaths(pending, pendingManagedPaths(episodes, playlists, resolver, options.PreservePaths))
	if len(pendingPaths) > 0 {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if err := options.Files.SavePendingManagedPaths(deviceRoot, pendingPaths); err != nil {
			return result, fmt.Errorf("save pending episode ownership: %w", err)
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
		changed, err := syncEpisodeBatch(ctx, client, stagingDir, deviceRoot, chunk, nil, nil, feedNames, resolver, options, &result, skipped, preparationProgress, fileProgress, warning, false, batchNumber)
		if err != nil {
			result.MediaChanged = mediaChanged || changed
			return result, fmt.Errorf("apply episode chunk: %w", err)
		}
		mediaChanged = mediaChanged || changed
	}
	revalidationStarted := time.Now()
	if plan.summary.OnDevice > 0 {
		reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationRevalidationStarted, Total: plan.summary.OnDevice})
	}
	late, err := revalidateDeviceReuse(ctx, deviceRoot, plan.episodes, resolver, signatures, options, warning)
	if err != nil {
		result.MediaChanged = mediaChanged
		return result, err
	}
	if plan.summary.OnDevice > 0 {
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationRevalidationCompleted, Total: plan.summary.OnDevice,
			Duration: time.Since(revalidationStarted),
		})
	}
	lateChunks := episodePreparationChunks(late, options.MediaOps.MaxDownloadSize())
	for index, chunk := range lateChunks {
		batchNumber := 0
		if len(plan.chunks)+len(lateChunks) > 1 {
			batchNumber = len(plan.chunks) + index + 1
		}
		changed, err := syncEpisodeBatch(ctx, client, stagingDir, deviceRoot, chunk, nil, nil, feedNames, resolver, options, &result, skipped, preparationProgress, fileProgress, warning, false, batchNumber)
		if err != nil {
			result.MediaChanged = mediaChanged || changed
			return result, fmt.Errorf("apply revalidated episode chunk: %w", err)
		}
		mediaChanged = mediaChanged || changed
	}
	changed, err := syncEpisodeBatch(ctx, client, stagingDir, deviceRoot, plan.episodes, playlists, managed, feedNames, resolver, options, &result, skipped, preparationProgress, fileProgress, warning, true, 0)
	if err != nil {
		result.MediaChanged = mediaChanged || changed
		return result, err
	}
	mediaChanged = mediaChanged || changed
	if pendingActive {
		if err := options.Files.ClearPendingManagedPaths(deviceRoot); err != nil {
			result.MediaChanged = mediaChanged
			return result, fmt.Errorf("clear pending episode ownership: %w", err)
		}
	}
	if err := saveEpisodeSignatures(deviceRoot, episodes, signatures, options, resolver); err != nil {
		result.MediaChanged = mediaChanged
		return result, err
	}
	result.MediaChanged = mediaChanged
	return result, nil
}

func syncEpisodeBatch(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, items []*episodePreparation, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, result *EpisodeSyncResult, skipped map[string]struct{}, progress *preparationProgress, fileProgress FileProgressFunc, warning WarningFunc, final bool, batchNumber int) (bool, error) {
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
		result.Prepared++
		switch action {
		case PreparationOnDevice:
			result.OnDevice++
		case PreparationRepair:
			result.Repaired++
		case PreparationCache:
			result.FromCache++
		case PreparationDownload:
			result.Downloaded++
		}
		completed := progress.Report(0, 0, item.episode, reused)
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationEpisodeReady, Completed: completed, Total: progress.total,
			Episode: item.episode, Action: action, Source: source,
		})
	}
	reportSkipped := func(item *episodePreparation, source deviceport.MediaSource, reason error) {
		item.state = episodeSkipped
		skipped[item.relative] = struct{}{}
		options.SkippedEpisodePaths[item.episode.IdentityKey()] = item.relative
		result.Skipped++
		result.Failures = append(result.Failures, EpisodeFailure{Episode: item.episode, Err: reason})
		completed := progress.Report(0, 0, item.episode, false)
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationEpisodeSkipped, Completed: completed, Total: progress.total,
			Episode: item.episode, Action: PreparationSkipped, Source: source, Err: reason,
		})
	}
	reportFailed := func(item *episodePreparation, err error) {
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationEpisodeFailed, Completed: progress.completed, Total: progress.total,
			Episode: item.episode, Action: PreparationFailed, Err: err,
		})
	}
	acquisitions := acquireEpisodeBatch(ctx, client, stagingDir, items, feedNames, resolver, options)
	for _, item := range items {
		if acquired, exists := acquisitions.outcomes[item]; exists {
			staged = append(staged, acquired.paths...)
		}
	}
	if acquisitions.fatal != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if acquisitions.fatalEpisode.GUID != "" || acquisitions.fatalEpisode.Enclosure.URL != "" {
			reportPreparation(options.ReportPreparation, PreparationEvent{
				Stage: PreparationEpisodeFailed, Completed: progress.completed, Total: progress.total,
				Episode: acquisitions.fatalEpisode, Action: PreparationFailed, Err: acquisitions.fatal,
			})
			return false, fmt.Errorf("acquire episode %q: %w", acquisitions.fatalEpisode.Title, acquisitions.fatal)
		}
		return false, acquisitions.fatal
	}
	completeAcquisition := func(item *episodePreparation, candidate *deviceport.CachedMediaCandidate, retainExistingOnFailure bool) error {
		current := item.episode
		item.cacheCandidate = candidate
		if item.existingReadError != nil {
			warn(warning, fmt.Sprintf("unreadable existing episode %q: %v; redownloading", current.Title, item.existingReadError))
		}
		acquired, exists := acquisitions.outcomes[item]
		if !exists {
			reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationAcquisitionStarted, Episode: current, Action: item.action})
			acquired = acquirePreparedEpisode(ctx, client, stagingDir, item, feedNames, resolver, options.MediaOps, acquisitions.processing, func(event PreparationEvent) {
				reportPreparation(options.ReportPreparation, event)
			})
			reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationAcquisitionWorkerCompleted, Episode: current, Action: item.action, Source: acquired.source, Err: acquired.err})
			staged = append(staged, acquired.paths...)
		}
		downloaded := acquired.media
		source := acquired.source
		err := acquired.err
		if err != nil {
			if ctx.Err() != nil {
				reportFailed(item, ctx.Err())
				return ctx.Err()
			}
			if retainExistingOnFailure {
				keep = append(keep, item.relative)
				warn(warning, fmt.Sprintf("could not redownload %q: %v; keeping existing file", current.Title, err))
				reportSkipped(item, source, err)
				return nil
			}
			if isHostResourceFailure(err) {
				reportFailed(item, err)
				return fmt.Errorf("acquire episode %q: %w", current.Title, err)
			}
			warn(warning, fmt.Sprintf("skipping %q: %v", current.Title, err))
			reportSkipped(item, source, err)
			return nil
		}
		target := acquired.target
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
			reportPreparation(options.ReportPreparation, PreparationEvent{
				Stage: PreparationProcessingQueued, Episode: current, Action: PreparationRepair,
				Operation: ProcessingRepairDeviceMP3,
			})
			reportPreparation(options.ReportPreparation, PreparationEvent{
				Stage: PreparationProcessingStarted, Episode: current, Action: PreparationRepair,
				Operation: ProcessingRepairDeviceMP3,
			})
			changed, metadataErr := options.MediaOps.NormalizeMP3(ctx, stagedPath, feedNames[current.FeedID], current)
			reportPreparation(options.ReportPreparation, PreparationEvent{
				Stage: PreparationProcessingCompleted, Episode: current, Action: PreparationRepair,
				Operation: ProcessingRepairDeviceMP3, Err: metadataErr,
			})
			if metadataErr != nil {
				if isHostResourceFailure(metadataErr) {
					reportFailed(item, metadataErr)
					return false, fmt.Errorf("normalize metadata for %q: %w", current.Title, metadataErr)
				}
				keep = append(keep, relative)
				warn(warning, fmt.Sprintf("could not repair metadata for %q: %v; keeping existing file", current.Title, metadataErr))
				reportSkipped(item, "", metadataErr)
				continue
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
	retainedMarkers := make(map[string]struct{}, len(retained))
	for _, relative := range retained {
		options.RetainedPaths[relative] = struct{}{}
		if marker := managedPathIdentityMarker(relative); marker != "" {
			retainedMarkers[marker] = struct{}{}
		}
	}
	for index := range result.Failures {
		if relative := options.SkippedEpisodePaths[result.Failures[index].Episode.IdentityKey()]; relative != "" {
			if _, exists := retainedMarkers[managedPathIdentityMarker(relative)]; exists {
				result.Failures[index].Preserved = true
				result.Preserved++
			}
		}
	}
	if managed != nil || playlists != nil {
		reconcileSkippedEpisodePaths(options, skipped, retained)
	}
	keep = appendUniquePaths(keep, retained)
	planPlaylists := filterSkippedPlaylists(playlists, skipped, retained, options.PathReplacements, options.PreservePlaylists, final)
	if final && len(result.Failures) > 0 && options.PartialPlan != nil {
		unavailable := make(map[string]catalog.Episode, len(result.Failures))
		for _, failure := range result.Failures {
			if !failure.Preserved {
				unavailable[failure.Episode.IdentityKey()] = failure.Episode
			}
		}
		if len(unavailable) > 0 {
			planPlaylists, keep, err = options.PartialPlan(unavailable, planPlaylists, keep)
			if err != nil {
				return false, fmt.Errorf("reconcile partial episode plan: %w", err)
			}
			planPlaylists = restorePreservedPlaylists(planPlaylists, options.PreservePlaylists)
		}
	}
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
	keep = excludeCopyDestinations(appendUniquePaths(keep, options.PreservePaths), copies)
	if final {
		planPlaylists = retainManagedPathsInManifest(planPlaylists, appendUniquePaths(options.PreservePaths, keep))
	}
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
	result.Transferred += len(plan.Copies)
	return mediaChanged(plan), nil
}
