package device

import (
	"context"
	"net/http"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func (operations *classifiedMediaOperations) MaxDownloadSize() int64 {
	if operations.maxDownloadSize > 0 {
		return operations.maxDownloadSize
	}
	return testMaxDownloadSize
}

func (orderedMediaOperations) MaxDownloadSize() int64 {
	return testMaxDownloadSize
}

func (*classifiedMediaOperations) ReleaseCacheCandidate(catalog.Episode, deviceport.CachedMediaCandidate) {
}

func (orderedMediaOperations) ReleaseCacheCandidate(catalog.Episode, deviceport.CachedMediaCandidate) {
}

func TestCacheCandidatesAreRetrievedBeforeNewDownloads(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	operations := &classifiedMediaOperations{cacheGUID: "cached"}
	episodes := []catalog.Episode{preparationEpisode("download"), preparationEpisode("cached")}
	if err := Episodes(context.Background(), &http.Client{}, staging, root, episodes, nil, nil, resolver, EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}); err != nil {
		t.Fatal(err)
	}
	if len(operations.acquisitions) != 2 || operations.acquisitions[0] != deviceport.MediaSourceCache || operations.acquisitions[1] != deviceport.MediaSourceNetwork {
		t.Fatalf("acquisition order = %v, want cached media before new downloads", operations.acquisitions)
	}
}
