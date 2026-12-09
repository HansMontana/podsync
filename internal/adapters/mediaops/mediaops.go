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
	return Operations{maxDownloadSize: maxDownloadSize, extractVideoAudio: enabled}
}

func NewWithHostCache(maxDownloadSize int64, extractVideoAudio bool, cacheDirectory string, cacheMaxBytes int64, warn func(string)) Operations {
	operations := NewWithVideoAudioExtraction(maxDownloadSize, extractVideoAudio)
	if cacheMaxBytes > 0 {
		operations.cache = downloadcache.New(cacheDirectory, cacheMaxBytes)
		operations.cacheWarning = &cacheWarning{warn: warn}
	}
	return operations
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
	if !found {
		return operations.AcquireEpisode(ctx, client, episode, stagingDir, nil)
	}
	return operations.AcquireEpisode(ctx, client, episode, stagingDir, &candidate)
}

func (operations Operations) AcquireEpisode(ctx context.Context, client *http.Client, episode catalog.Episode, stagingDir string, candidate *deviceport.CachedMediaCandidate) (deviceport.DownloadedMedia, bool, error) {
	if candidate != nil && operations.cache != nil {
		path, videoCandidate, err := operations.cache.LoadCandidate(ctx, episode, *candidate, stagingDir)
		if err == nil {
			return operations.finishDownload(ctx, episode, path, videoCandidate, stagingDir, true)
		}
		if ctx.Err() != nil {
			return deviceport.DownloadedMedia{}, false, ctx.Err()
		}
		operations.warnCache(fmt.Sprintf("episode cache candidate unavailable for %q: %v; downloading fresh", episode.Title, err))
	}
	maxDownloadSize := operations.maxDownloadSize
	if maxDownloadSize <= 0 {
		maxDownloadSize = download.DefaultMaxEpisodeDownloadSize
	}
	path, videoCandidate, err := download.EpisodeWithVideoCandidate(ctx, client, episode, stagingDir, maxDownloadSize, operations.extractVideoAudio)
	if err != nil {
		return deviceport.DownloadedMedia{}, errors.Is(err, download.ErrUnsupportedMedia), err
	}
	return operations.finishDownload(ctx, episode, path, videoCandidate, stagingDir, false)
}

func (operations Operations) finishDownload(ctx context.Context, episode catalog.Episode, path string, videoCandidate bool, stagingDir string, cacheHit bool) (deviceport.DownloadedMedia, bool, error) {
	source := deviceport.MediaSourceNetwork
	if cacheHit {
		source = deviceport.MediaSourceCache
	}
	if !videoCandidate {
		if !cacheHit {
			if err := operations.storeOriginal(ctx, episode, path, false); err != nil {
				return deviceport.DownloadedMedia{Source: source}, false, err
			}
		}
		return deviceport.DownloadedMedia{Path: path, Source: source}, false, nil
	}
	if !operations.extractVideoAudio {
		_ = os.Remove(path)
		return deviceport.DownloadedMedia{Source: source}, true, &download.UnsupportedMediaError{Detected: "video response; audio extraction is disabled"}
	}

	extractedPath, extension, extractErr := extractVideoAudio(ctx, path, stagingDir)
	if extractErr == nil && !cacheHit {
		if err := operations.storeOriginal(ctx, episode, path, true); err != nil {
			_ = os.Remove(path)
			return deviceport.DownloadedMedia{Source: source}, false, err
		}
	}
	if removeErr := os.Remove(path); removeErr != nil && extractErr == nil {
		extractErr = fmt.Errorf("remove staged video after extraction: %w", removeErr)
	}
	if extractErr != nil {
		if err := ctx.Err(); err != nil {
			return deviceport.DownloadedMedia{Source: source}, false, err
		}
		if errors.Is(extractErr, context.Canceled) || errors.Is(extractErr, context.DeadlineExceeded) {
			return deviceport.DownloadedMedia{Source: source}, false, extractErr
		}
		return deviceport.DownloadedMedia{Source: source}, true, fmt.Errorf("%w: extract audio from video: %v", download.ErrUnsupportedMedia, extractErr)
	}
	return deviceport.DownloadedMedia{Path: extractedPath, Extension: extension, Source: source}, false, nil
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

func (Operations) NormalizeMP3(path, feedName string, episode catalog.Episode) (bool, error) {
	return metadata.NormalizeMP3(path, feedName, episode)
}
