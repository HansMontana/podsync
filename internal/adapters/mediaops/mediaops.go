package mediaops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"

	"github.com/HansMontana/podsync/internal/adapters/download"
	"github.com/HansMontana/podsync/internal/adapters/downloadcache"
	"github.com/HansMontana/podsync/internal/adapters/metadata"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

// Operations composes the technical media adapters used by device sync.
type Operations struct {
	maxDownloadSize   int64
	extractVideoAudio bool
	cache             *downloadcache.Cache
	cacheWarning      *cacheWarning
}

type cacheWarning struct {
	once sync.Once
	warn func(string)
}

func New() Operations {
	return NewWithMaxDownloadSize(download.DefaultMaxEpisodeDownloadSize)
}

// NewWithMaxDownloadSize sets the per-episode download limit in bytes.
func NewWithMaxDownloadSize(maxDownloadSize int64) Operations {
	return Operations{maxDownloadSize: maxDownloadSize}
}

func NewWithVideoAudioExtraction(maxDownloadSize int64, enabled bool) Operations {
	operations := NewWithMaxDownloadSize(maxDownloadSize)
	operations.extractVideoAudio = enabled
	return operations
}

func NewWithHostCache(maxDownloadSize int64, extractVideoAudio bool, cacheDirectory string, cacheMaxBytes int64, warn func(string)) Operations {
	operations := NewWithVideoAudioExtraction(maxDownloadSize, extractVideoAudio)
	if cacheMaxBytes > 0 {
		operations.cache = downloadcache.New(cacheDirectory, cacheMaxBytes)
		operations.cacheWarning = &cacheWarning{warn: warn}
	}
	return operations
}

func (operations Operations) MaxDownloadSize() int64 {
	if operations.maxDownloadSize <= 0 {
		return download.DefaultMaxEpisodeDownloadSize
	}
	return operations.maxDownloadSize
}

func (operations Operations) ReleaseCacheCandidate(episode catalog.Episode, candidate deviceport.CachedMediaCandidate) {
	if operations.cache != nil {
		operations.cache.ReleaseCandidate(episode, candidate.LeaseID)
	}
}

func (operations Operations) ProbeCache(ctx context.Context, episode catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	if operations.cache == nil {
		return deviceport.CachedMediaCandidate{}, false, nil
	}
	candidate, found, err := operations.cache.Probe(ctx, episode)
	if err != nil {
		if ctx.Err() != nil {
			return deviceport.CachedMediaCandidate{}, false, ctx.Err()
		}
		operations.warnCache(fmt.Sprintf("episode cache unavailable for %q: %v; downloading fresh", episode.Title, err))
		return deviceport.CachedMediaCandidate{}, false, nil
	}
	if found && candidate.VideoCandidate && !operations.extractVideoAudio {
		operations.cache.ReleaseCandidate(episode, candidate.LeaseID)
		return deviceport.CachedMediaCandidate{}, false, nil
	}
	return candidate, found, nil
}

// DownloadEpisode is the standalone path used by callers that do not perform
// an episode-wide cache comparison first.
func (operations Operations) DownloadEpisode(ctx context.Context, client *http.Client, episode catalog.Episode, stagingDir string) (deviceport.DownloadedMedia, bool, error) {
	candidate, found, err := operations.ProbeCache(ctx, episode)
	if err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	var candidatePointer *deviceport.CachedMediaCandidate
	if !found {
		candidatePointer = nil
	} else {
		candidatePointer = &candidate
	}
	acquired, unsupported, err := operations.AcquireEpisode(ctx, client, episode, stagingDir, candidatePointer, nil)
	if err != nil {
		if acquired.Path != "" {
			_ = os.Remove(acquired.Path)
		}
		return deviceport.DownloadedMedia{}, unsupported, err
	}
	prepared, unsupported, err := operations.PrepareEpisode(ctx, episode, stagingDir, acquired, nil)
	if err != nil {
		if acquired.Path != "" {
			_ = os.Remove(acquired.Path)
		}
		if prepared.Path != "" && prepared.Path != acquired.Path {
			_ = os.Remove(prepared.Path)
		}
		return deviceport.DownloadedMedia{}, unsupported, err
	}
	if acquired.Path != "" && acquired.Path != prepared.Path {
		if err := os.Remove(acquired.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(prepared.Path)
			return deviceport.DownloadedMedia{}, false, fmt.Errorf("remove staged original media: %w", err)
		}
	}
	return prepared, false, nil
}

func (operations Operations) AcquireEpisode(ctx context.Context, client *http.Client, episode catalog.Episode, stagingDir string, candidate *deviceport.CachedMediaCandidate, progress deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	if candidate != nil && operations.cache != nil {
		reportMediaAcquisition(progress, deviceport.MediaAcquisitionEvent{Stage: deviceport.MediaAcquisitionCacheStarted})
		path, videoCandidate, err := operations.cache.LoadCandidate(ctx, episode, *candidate, stagingDir)
		reportMediaAcquisition(progress, deviceport.MediaAcquisitionEvent{Stage: deviceport.MediaAcquisitionCacheCompleted, Err: err})
		if err == nil {
			return deviceport.DownloadedMedia{Path: path, VideoCandidate: videoCandidate, Source: deviceport.MediaSourceCache}, false, nil
		}
		if ctx.Err() != nil {
			return deviceport.DownloadedMedia{}, false, ctx.Err()
		}
		var stagingError *downloadcache.StagingError
		if errors.As(err, &stagingError) {
			return deviceport.DownloadedMedia{}, false, fmt.Errorf("retrieve cached media for %q: %w", episode.Title, err)
		}
		operations.warnCache(fmt.Sprintf("episode cache candidate unavailable for %q: %v; downloading fresh", episode.Title, err))
	}
	reportMediaAcquisition(progress, deviceport.MediaAcquisitionEvent{Stage: deviceport.MediaAcquisitionDownloadStarted})
	var reportProgress download.ProgressReporter
	if progress != nil {
		reportProgress = func(update download.Progress) {
			reportMediaAcquisition(progress, deviceport.MediaAcquisitionEvent{
				Stage: deviceport.MediaAcquisitionDownloadProgress, Bytes: update.Bytes, TotalBytes: update.TotalBytes,
			})
		}
	}
	path, videoCandidate, err := download.EpisodeWithVideoCandidateProgress(ctx, client, episode, stagingDir, operations.MaxDownloadSize(), operations.extractVideoAudio, reportProgress)
	if err != nil {
		reportMediaAcquisition(progress, deviceport.MediaAcquisitionEvent{Stage: deviceport.MediaAcquisitionDownloadCompleted, Err: err})
		return deviceport.DownloadedMedia{}, errors.Is(err, download.ErrUnsupportedMedia), err
	}
	reportMediaAcquisition(progress, deviceport.MediaAcquisitionEvent{Stage: deviceport.MediaAcquisitionDownloadCompleted})
	media := deviceport.DownloadedMedia{Path: path, VideoCandidate: videoCandidate, CacheOriginal: videoCandidate, Source: deviceport.MediaSourceNetwork}
	if !videoCandidate {
		if err := operations.storeOriginal(ctx, episode, path, false); err != nil {
			return media, false, err
		}
	}
	return media, false, nil
}

func reportMediaAcquisition(report deviceport.MediaAcquisitionReporter, event deviceport.MediaAcquisitionEvent) {
	if report != nil {
		report(event)
	}
}

// PrepareEpisode converts an acquired video candidate. The original staged
// path remains owned by the caller and is removed after conversion completes.
func (operations Operations) PrepareEpisode(ctx context.Context, episode catalog.Episode, stagingDir string, media deviceport.DownloadedMedia, report deviceport.MediaProcessingReporter) (deviceport.DownloadedMedia, bool, error) {
	if !media.VideoCandidate {
		return media, false, nil
	}
	if !operations.extractVideoAudio {
		return media, true, &download.UnsupportedMediaError{Detected: "video response; audio extraction is disabled"}
	}

	extractedPath, extension, extractErr := extractVideoAudioWithProgress(ctx, media.Path, stagingDir, report)
	if extractErr != nil {
		if err := ctx.Err(); err != nil {
			return media, false, err
		}
		if errors.Is(extractErr, context.Canceled) || errors.Is(extractErr, context.DeadlineExceeded) {
			return media, false, extractErr
		}
		return media, true, fmt.Errorf("%w: extract audio from video: %v", download.ErrUnsupportedMedia, extractErr)
	}
	if media.CacheOriginal {
		if err := operations.storeOriginal(ctx, episode, media.Path, true); err != nil {
			_ = os.Remove(extractedPath)
			return media, false, err
		}
	}
	return deviceport.DownloadedMedia{Path: extractedPath, Extension: extension, Source: media.Source}, false, nil
}

func (operations Operations) storeOriginal(ctx context.Context, episode catalog.Episode, path string, videoCandidate bool) error {
	if operations.cache == nil {
		return nil
	}
	if _, err := operations.cache.Store(ctx, episode, path, videoCandidate); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		operations.warnCache(fmt.Sprintf("could not cache episode %q: %v", episode.Title, err))
	}
	return nil
}

func (operations Operations) warnCache(message string) {
	if operations.cacheWarning == nil || operations.cacheWarning.warn == nil {
		return
	}
	operations.cacheWarning.once.Do(func() { operations.cacheWarning.warn(message) })
}

func (Operations) NeedsNormalization(path string, episode catalog.Episode) (bool, error) {
	return metadata.NeedsNormalization(path, episode)
}

func (operations Operations) NormalizeMP3(ctx context.Context, path, feedName string, episode catalog.Episode) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	changed, err := metadata.NormalizeMP3(path, feedName, episode)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return changed, err
}
