package device

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

type episodePreparation struct {
	episode           catalog.Episode
	relative          string
	action            PreparationAction
	cacheCandidate    *deviceport.CachedMediaCandidate
	existingSize      int64
	existingReadError error
	fallbackExisting  bool
	state             episodePreparationState
	actualRelative    string
}

const minimumPlausibleEnclosureLength = int64(1024)

type episodePreparationState uint8

const (
	episodePending episodePreparationState = iota
	episodeReady
	episodeSkipped
)

type episodePreparationPlan struct {
	episodes []*episodePreparation
	chunks   [][]*episodePreparation
	summary  PreparationSummary
}

func planEpisodePreparation(ctx context.Context, deviceRoot string, episodes []catalog.Episode, resolver PathResolver, signatures map[string]string, options EpisodeSyncOptions, warning WarningFunc) (planned *episodePreparationPlan, planErr error) {
	plan := &episodePreparationPlan{episodes: make([]*episodePreparation, 0, len(episodes))}
	defer func() {
		if planErr != nil {
			releaseCacheCandidates(options.MediaOps, plan.episodes)
		}
	}()
	comparisonStarted := time.Now()
	reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationComparing, Total: len(episodes)})
	for index, current := range episodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationComparisonItemStarted, Completed: index, Total: len(episodes), Episode: current,
		})
		relative := resolvedEpisodePath(current, resolver, options.EpisodePaths)
		exists, size, err := inspectReusableFile(deviceRoot, relative, resolver.SourcePathFor(current), current, signatures, options.ownership.paths, options.Files)
		if err != nil {
			return nil, fmt.Errorf("compare existing episode %q: %w", current.Title, err)
		}
		item := &episodePreparation{episode: current, relative: relative, existingSize: size, fallbackExisting: size > 0}
		switch {
		case !exists:
			item.action = PreparationDownload
		case options.VerifyMedia && isMP3(current, relative):
			reportPreparation(options.ReportPreparation, PreparationEvent{
				Stage: PreparationMediaValidationStarted, Episode: current, Operation: ProcessingValidateMedia,
			})
			var needsNormalization bool
			err := retryExistingRead(ctx, func() error {
				var checkErr error
				needsNormalization, checkErr = options.MediaOps.NeedsNormalization(filepath.Join(deviceRoot, filepath.FromSlash(relative)), current)
				return checkErr
			})
			reportPreparation(options.ReportPreparation, PreparationEvent{
				Stage: PreparationMediaValidationCompleted, Episode: current, Operation: ProcessingValidateMedia, Err: err,
			})
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				item.action = PreparationDownload
				item.existingReadError = err
				item.fallbackExisting = true
			} else if needsNormalization {
				item.action = PreparationRepair
			} else {
				item.action = PreparationOnDevice
			}
		default:
			item.action = PreparationOnDevice
		}
		if item.action == PreparationDownload {
			candidate, found, probeErr := options.MediaOps.ProbeCache(ctx, current)
			if probeErr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				warn(warning, fmt.Sprintf("episode cache comparison failed for %q: %v; will download", current.Title, probeErr))
			} else if found {
				item.action = PreparationCache
				item.cacheCandidate = &candidate
			}
		}
		switch item.action {
		case PreparationOnDevice:
			plan.summary.OnDevice++
		case PreparationRepair:
			plan.summary.RepairExisting++
		case PreparationCache:
			plan.summary.CacheCandidates++
		case PreparationDownload:
			plan.summary.DownloadsNeeded++
		}
		plan.episodes = append(plan.episodes, item)
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationComparing, Completed: index + 1, Total: len(episodes), Episode: current, Action: item.action,
		})
	}
	plan.chunks = episodePreparationChunks(plan.episodes, options.MediaOps.MaxDownloadSize())
	reportPreparation(options.ReportPreparation, PreparationEvent{
		Stage: PreparationCompared, Total: len(episodes), Summary: plan.summary,
		Duration: time.Since(comparisonStarted),
	})
	return plan, nil
}

func releaseCacheCandidates(operations MediaOperations, episodes []*episodePreparation) {
	for _, item := range episodes {
		if item.cacheCandidate == nil {
			continue
		}
		operations.ReleaseCacheCandidate(item.episode, *item.cacheCandidate)
		item.cacheCandidate = nil
	}
}

func episodePreparationChunks(episodes []*episodePreparation, maxDownloadSize int64) [][]*episodePreparation {
	var chunks [][]*episodePreparation
	var chunk []*episodePreparation
	var chunkBytes int64
	preparing := make([]*episodePreparation, 0, len(episodes))
	for _, item := range episodes {
		if item.action != PreparationOnDevice {
			preparing = append(preparing, item)
		}
	}
	sort.SliceStable(preparing, func(i, j int) bool {
		return preparationOrder(preparing[i].action) < preparationOrder(preparing[j].action)
	})

	flush := func() {
		if len(chunk) > 0 {
			chunks = append(chunks, chunk)
			chunk = nil
			chunkBytes = 0
		}
	}
	for _, item := range preparing {
		size := preparationEstimatedSize(item, maxDownloadSize)
		if len(chunk) >= chunkEpisodeLimit || (size > 0 && len(chunk) > 0 && (chunkBytes >= chunkTargetBytes || size > chunkTargetBytes-chunkBytes)) {
			flush()
		}
		chunk = append(chunk, item)
		if size > 0 {
			chunkBytes += size
		}
	}
	flush()
	return chunks
}

func preparationEstimatedSize(item *episodePreparation, maxDownloadSize int64) int64 {
	if maxDownloadSize <= 0 {
		maxDownloadSize = chunkTargetBytes
	}

	estimate := item.episode.Enclosure.Length
	if estimate <= minimumPlausibleEnclosureLength || estimate > maxDownloadSize {
		estimate = maxDownloadSize
	}

	switch item.action {
	case PreparationRepair:
		if item.existingSize > estimate {
			estimate = item.existingSize
		}
	case PreparationCache:
		if item.cacheCandidate != nil && item.cacheCandidate.Size > estimate {
			estimate = item.cacheCandidate.Size
		}
	}
	return estimate
}

func preparationOrder(action PreparationAction) int {
	switch action {
	case PreparationCache:
		return 0
	case PreparationRepair:
		return 1
	default:
		return 2
	}
}

func revalidateDeviceReuse(ctx context.Context, deviceRoot string, episodes []*episodePreparation, resolver PathResolver, signatures map[string]string, options EpisodeSyncOptions, warning WarningFunc) ([]*episodePreparation, error) {
	var unavailable []*episodePreparation
	probeReplacement := func(item *episodePreparation) error {
		item.action = PreparationDownload
		item.cacheCandidate = nil
		candidate, found, err := options.MediaOps.ProbeCache(ctx, item.episode)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			warn(warning, fmt.Sprintf("episode cache comparison failed for %q: %v; will download", item.episode.Title, err))
		} else if found {
			item.action = PreparationCache
			item.cacheCandidate = &candidate
		}
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationReclassified, Episode: item.episode, Action: item.action,
		})
		return nil
	}
	for _, item := range episodes {
		if item.action != PreparationOnDevice || item.state != episodePending {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		exists, size, err := inspectReusableFile(deviceRoot, item.relative, resolver.SourcePathFor(item.episode), item.episode, signatures, options.ownership.paths, options.Files)
		if err != nil {
			return nil, fmt.Errorf("revalidate existing episode %q: %w", item.episode.Title, err)
		}
		if !exists {
			warn(warning, fmt.Sprintf("existing episode %q became unavailable after comparison; replacing it", item.episode.Title))
			item.existingSize = 0
			item.fallbackExisting = false
			if err := probeReplacement(item); err != nil {
				return nil, err
			}
			unavailable = append(unavailable, item)
			continue
		}
		item.existingSize = size
		if !options.VerifyMedia || !isMP3(item.episode, item.relative) {
			continue
		}
		needsNormalization := false
		err = retryExistingRead(ctx, func() error {
			var checkErr error
			needsNormalization, checkErr = options.MediaOps.NeedsNormalization(filepath.Join(deviceRoot, filepath.FromSlash(item.relative)), item.episode)
			return checkErr
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			warn(warning, fmt.Sprintf("existing episode %q became unreadable after comparison: %v; downloading fresh", item.episode.Title, err))
			item.existingReadError = err
			item.fallbackExisting = true
			if err := probeReplacement(item); err != nil {
				return nil, err
			}
			unavailable = append(unavailable, item)
			continue
		}
		if needsNormalization {
			warn(warning, fmt.Sprintf("existing episode %q needs repair after comparison", item.episode.Title))
			item.action = PreparationRepair
			reportPreparation(options.ReportPreparation, PreparationEvent{
				Stage: PreparationReclassified, Episode: item.episode, Action: item.action,
			})
			unavailable = append(unavailable, item)
		}
	}
	return unavailable, nil
}

func inspectReusableFile(deviceRoot, relative, sourceRelative string, current catalog.Episode, signatures map[string]string, previouslyOwned map[string]struct{}, files DeviceFiles) (bool, int64, error) {
	fileInfo, err := inspectMediaDestination(deviceRoot, relative, previouslyOwned, files)
	if err != nil {
		return false, 0, err
	}
	if fileInfo == nil {
		return false, 0, nil
	}
	if fileInfo.Size() == 0 {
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

func inspectMediaDestination(deviceRoot, relative string, previouslyOwned map[string]struct{}, files DeviceFiles) (os.FileInfo, error) {
	path, err := files.SafeDevicePath(deviceRoot, relative, false)
	if err != nil {
		return nil, err
	}
	fileInfo, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, exists := previouslyOwned[relative]; !exists {
		return nil, &deviceport.UnmanagedMediaDestinationError{Relative: relative, BeforeMutation: true}
	}
	if fileInfo.Mode()&os.ModeSymlink != 0 || !fileInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("previously managed media destination %q is not a non-empty regular file", relative)
	}
	return fileInfo, nil
}
