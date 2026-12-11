package device

import (
	"context"
	"net/http"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

// MediaOperations provides acquisition and media preparation for device sync.
// Implementations own the technical details of cache, download, conversion,
// and metadata operations.
type MediaOperations interface {
	// MaxDownloadSize reports the configured per-episode network download limit.
	MaxDownloadSize() int64
	// ProbeCache returns a provisional candidate without retrieving media.
	ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error)
	// AcquireEpisode retrieves original media from a candidate or downloads it.
	AcquireEpisode(context.Context, *http.Client, catalog.Episode, string, *deviceport.CachedMediaCandidate, deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error)
	// PrepareEpisode converts an acquired video candidate into audio when enabled.
	PrepareEpisode(context.Context, catalog.Episode, string, deviceport.DownloadedMedia) (deviceport.DownloadedMedia, bool, error)
	NeedsNormalization(string, catalog.Episode) (bool, error)
	NormalizeMP3(context.Context, string, string, catalog.Episode) (bool, error)
}
