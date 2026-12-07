package mediaops

import (
	"context"
	"errors"
	"net/http"

	"github.com/HansMontana/podsync/internal/adapters/download"
	"github.com/HansMontana/podsync/internal/adapters/metadata"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

// Operations composes the technical media adapters used by device sync.
type Operations struct {
	maxDownloadSize int64
}

func New() Operations {
	return NewWithMaxDownloadSize(download.DefaultMaxEpisodeDownloadSize)
}

// NewWithMaxDownloadSize sets the per-episode download limit in bytes.
func NewWithMaxDownloadSize(maxDownloadSize int64) Operations {
	return Operations{maxDownloadSize: maxDownloadSize}
}

func (operations Operations) DownloadEpisode(ctx context.Context, client *http.Client, episode catalog.Episode, stagingDir string) (string, bool, error) {
	maxDownloadSize := operations.maxDownloadSize
	if maxDownloadSize <= 0 {
		maxDownloadSize = download.DefaultMaxEpisodeDownloadSize
	}
	path, err := download.EpisodeWithLimit(ctx, client, episode, stagingDir, maxDownloadSize)
	return path, errors.Is(err, download.ErrUnsupportedMedia), err
}

func (Operations) NeedsNormalization(path string, episode catalog.Episode) (bool, error) {
	return metadata.NeedsNormalization(path, episode)
}

func (Operations) NormalizeMP3(path, feedName string, episode catalog.Episode) (bool, error) {
	return metadata.NormalizeMP3(path, feedName, episode)
}
