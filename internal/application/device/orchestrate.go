package device

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

type ProgressFunc func(completed, total int, current catalog.Episode, reused bool)
type WarningFunc func(message string)

// PartialPlanResult carries CLI-reconstructed playlists and retained fallback media paths.
type PartialPlanResult struct {
	Playlists     []PlaylistFile
	FallbackPaths []string
}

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
	PartialPlan         func(map[string]catalog.Episode, map[string]string, []PlaylistFile) (PartialPlanResult, error)
	ownership           *mediaOwnership
}

const (
	chunkTargetBytes  = int64(3 * 1024 * 1024 * 1024)
	chunkEpisodeLimit = 100
)

// SyncEpisodes returns episode-local failures separately so callers can finish
// committing device state before deciding how to report partial completion.
func SyncEpisodes(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) (result EpisodeSyncResult, syncErr error) {
	result = EpisodeSyncResult{Selected: len(episodes)}
	defer func() {
		for _, failure := range result.Failures {
			warn(warning, episodeFailureWarning(failure, feedNames, syncErr == nil))
		}
	}()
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
	destinationOwners, err := plannedMediaDestinations(episodes, resolver, options.EpisodePaths)
	if err != nil {
		return result, fmt.Errorf("validate episode media destinations: %w", err)
	}
	ownership := loadMediaOwnership(managed)
	signatures, err := options.Files.LoadMediaSignatures(deviceRoot)
	if err != nil {
		return result, fmt.Errorf("load media signatures: %w", err)
	}
	ownership.signatures = signatures
	options.ownership = ownership
	preparationProgress := newPreparationProgress(len(episodes), resolver, progress)
	plan, err := planEpisodePreparation(ctx, deviceRoot, episodes, resolver, signatures, options, warning)
	if err != nil {
		return result, fmt.Errorf("compare selected episodes: %w", err)
	}
	defer releaseCacheCandidates(options.MediaOps, plan.episodes)
	reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationStarted, Total: len(episodes)})
	run := episodeSyncRun{
		client:              client,
		stagingDir:          stagingDir,
		deviceRoot:          deviceRoot,
		feedNames:           feedNames,
		resolver:            resolver,
		destinationOwners:   destinationOwners,
		options:             options,
		result:              &result,
		skipped:             make(map[string]struct{}),
		preparationProgress: preparationProgress,
		fileProgress:        fileProgress,
		warning:             warning,
	}
	mediaChanged := false
	for index, chunk := range plan.chunks {
		batchNumber := 0
		if len(plan.chunks) > 1 {
			batchNumber = index + 1
		}
		changed, err := run.syncEpisodeBatch(ctx, episodeSyncBatch{items: chunk, batchNumber: batchNumber})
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
		changed, err := run.syncEpisodeBatch(ctx, episodeSyncBatch{items: chunk, batchNumber: batchNumber})
		if err != nil {
			result.MediaChanged = mediaChanged || changed
			return result, fmt.Errorf("apply revalidated episode chunk: %w", err)
		}
		mediaChanged = mediaChanged || changed
	}
	changed, err := run.syncEpisodeBatch(ctx, episodeSyncBatch{
		items:     plan.episodes,
		playlists: playlists,
		managed:   managed,
		finalize:  true,
	})
	if err != nil {
		result.MediaChanged = mediaChanged || changed
		return result, err
	}
	mediaChanged = mediaChanged || changed
	if err := options.Files.ClearPendingManagedPaths(deviceRoot); err != nil {
		result.MediaChanged = mediaChanged
		return result, fmt.Errorf("clear pending episode ownership: %w", err)
	}
	if err := saveEpisodeSignatures(deviceRoot, episodes, ownership.signatures, options, resolver); err != nil {
		result.MediaChanged = mediaChanged
		return result, err
	}
	result.MediaChanged = mediaChanged
	return result, nil
}
