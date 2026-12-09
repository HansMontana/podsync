package device

import (
	"context"
	"net/http"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

// MediaOperations provides the media work required by device synchronization.
// Implementations own the technical details of downloading and tagging files.
type MediaOperations interface {
	// ProbeCache returns a provisional candidate without retrieving media.
	ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error)
	// AcquireEpisode retrieves a candidate or downloads fresh media when nil.
	AcquireEpisode(context.Context, *http.Client, catalog.Episode, string, *deviceport.CachedMediaCandidate) (deviceport.DownloadedMedia, bool, error)
	NeedsNormalization(string, catalog.Episode) (bool, error)
	NormalizeMP3(string, string, catalog.Episode) (bool, error)
}
