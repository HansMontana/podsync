package mediaops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/HansMontana/podsync/internal/adapters/download"
	"github.com/HansMontana/podsync/internal/adapters/metadata"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

// Operations composes the technical media adapters used by device sync.
type Operations struct {
	maxDownloadSize   int64
	extractVideoAudio bool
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

func (operations Operations) DownloadEpisode(ctx context.Context, client *http.Client, episode catalog.Episode, stagingDir string) (deviceport.DownloadedMedia, bool, error) {
	maxDownloadSize := operations.maxDownloadSize
	if maxDownloadSize <= 0 {
		maxDownloadSize = download.DefaultMaxEpisodeDownloadSize
	}
	path, videoCandidate, err := download.EpisodeWithVideoCandidate(ctx, client, episode, stagingDir, maxDownloadSize, operations.extractVideoAudio)
	if err != nil {
		return deviceport.DownloadedMedia{}, errors.Is(err, download.ErrUnsupportedMedia), err
	}
	if !videoCandidate {
		return deviceport.DownloadedMedia{Path: path}, false, nil
	}

	extractedPath, extension, extractErr := extractVideoAudio(ctx, path, stagingDir)
	if removeErr := os.Remove(path); removeErr != nil && extractErr == nil {
		extractErr = fmt.Errorf("remove staged video after extraction: %w", removeErr)
	}
	if extractErr != nil {
		if err := ctx.Err(); err != nil {
			return deviceport.DownloadedMedia{}, false, err
		}
		if errors.Is(extractErr, context.Canceled) || errors.Is(extractErr, context.DeadlineExceeded) {
			return deviceport.DownloadedMedia{}, false, extractErr
		}
		return deviceport.DownloadedMedia{}, true, fmt.Errorf("%w: extract audio from video: %v", download.ErrUnsupportedMedia, extractErr)
	}
	return deviceport.DownloadedMedia{Path: extractedPath, Extension: extension}, false, nil
}

func (Operations) NeedsNormalization(path string, episode catalog.Episode) (bool, error) {
	return metadata.NeedsNormalization(path, episode)
}

func (Operations) NormalizeMP3(path, feedName string, episode catalog.Episode) (bool, error) {
	return metadata.NormalizeMP3(path, feedName, episode)
}
