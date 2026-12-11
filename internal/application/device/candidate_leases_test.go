package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/mediaops"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestDuplicateCacheCandidatesStayProtectedAcrossChunks(t *testing.T) {
	var sharedRequests, pressureRequests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "audio/ogg")
		switch request.URL.Path {
		case "/shared":
			sharedRequests.Add(1)
			_, _ = w.Write([]byte("audio"))
		case "/pressure":
			pressureRequests.Add(1)
			_, _ = w.Write([]byte("other!"))
		default:
			http.NotFound(w, request)
		}
	}))
	defer server.Close()

	client := server.Client()
	staging, root := t.TempDir(), t.TempDir()
	operations := mediaops.NewWithHostCache(chunkTargetBytes, false, t.TempDir(), 10, nil)
	seed := catalog.Episode{FeedID: 1, GUID: "seed", Enclosure: catalog.Enclosure{URL: server.URL + "/shared", Type: "audio/ogg", Length: 3 << 29}}
	seedMedia, unsupported, err := operations.DownloadEpisode(context.Background(), client, seed, staging)
	if err != nil || unsupported {
		t.Fatalf("seed download = %+v, unsupported=%v, error=%v", seedMedia, unsupported, err)
	}
	if err := os.Remove(seedMedia.Path); err != nil {
		t.Fatal(err)
	}

	first := seed
	first.GUID = "duplicate-first"
	second := seed
	second.GUID = "duplicate-second"
	third := seed
	third.GUID = "duplicate-third"
	pressureEpisode := catalog.Episode{FeedID: 1, GUID: "pressure", Enclosure: catalog.Enclosure{URL: server.URL + "/pressure", Type: "audio/ogg", Length: 6}}
	episodes := []catalog.Episode{first, second, third, pressureEpisode}
	var acquiredSources []deviceport.MediaSource
	pressured := false
	options := EpisodeSyncOptions{
		MediaOps: operations,
		Files:    realDeviceFiles(),
		ReportPreparation: func(event PreparationEvent) {
			if event.Stage == PreparationAcquired && (event.Episode.GUID == first.GUID || event.Episode.GUID == second.GUID || event.Episode.GUID == third.GUID) {
				acquiredSources = append(acquiredSources, event.Source)
			}
		},
		BeforeFilePlan: func() error {
			if pressured {
				return nil
			}
			if len(acquiredSources) != 2 || acquiredSources[0] != deviceport.MediaSourceCache || acquiredSources[1] != deviceport.MediaSourceCache {
				return fmt.Errorf("cache pressure ran after %d duplicate acquisitions, want the first two cached episodes only", len(acquiredSources))
			}
			pressured = true
			pressureMedia, _, err := operations.AcquireEpisode(context.Background(), client, pressureEpisode, staging, nil, nil)
			if err != nil {
				return err
			}
			return os.Remove(pressureMedia.Path)
		},
	}
	if err := Episodes(context.Background(), client, staging, root, episodes, nil, nil, media.Resolver{1: "podcast"}, options); err != nil {
		t.Fatalf("chunked duplicate sync failed: %v", err)
	}
	if len(acquiredSources) != 3 || acquiredSources[0] != deviceport.MediaSourceCache || acquiredSources[1] != deviceport.MediaSourceCache || acquiredSources[2] != deviceport.MediaSourceCache {
		t.Fatalf("duplicate acquisition sources = %v, want all cache hits", acquiredSources)
	}
	if got := sharedRequests.Load(); got != 1 {
		t.Fatalf("shared enclosure requests = %d, want only the initial cache seed request", got)
	}
	if got := pressureRequests.Load(); got != 2 {
		t.Fatalf("cache-pressure requests = %d, want the inter-chunk and planned downloads", got)
	}
	if _, found, err := operations.ProbeCache(context.Background(), seed); err != nil || found {
		t.Fatalf("candidate remained pinned or cached after all uses: found=%v error=%v", found, err)
	}
}

func TestPlanningCancellationReleasesProbedCacheCandidate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "audio/ogg")
		if request.URL.Path == "/pressure" {
			_, _ = w.Write([]byte("other!"))
			return
		}
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	client := server.Client()
	staging := t.TempDir()
	operations := mediaops.NewWithHostCache(chunkTargetBytes, false, t.TempDir(), 10, nil)
	seed := catalog.Episode{FeedID: 1, GUID: "seed", Enclosure: catalog.Enclosure{URL: server.URL + "/shared", Type: "audio/ogg", Length: 3 << 29}}
	seedMedia, unsupported, err := operations.DownloadEpisode(context.Background(), client, seed, staging)
	if err != nil || unsupported {
		t.Fatalf("seed download = %+v, unsupported=%v, error=%v", seedMedia, unsupported, err)
	}
	if err := os.Remove(seedMedia.Path); err != nil {
		t.Fatal(err)
	}

	episode := seed
	episode.GUID = "selected"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err = EpisodesWithResolverAndProgressAndWarningsWithOptions(
		ctx, client, staging, t.TempDir(), []catalog.Episode{episode, preparationEpisode("unreached")}, nil, nil, nil,
		media.Resolver{1: "podcast"}, EpisodeSyncOptions{
			MediaOps: operations,
			Files:    realDeviceFiles(),
			ReportPreparation: func(event PreparationEvent) {
				if event.Stage == PreparationComparing && event.Completed == 1 {
					cancel()
				}
			},
		}, nil, nil, nil,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("planning cancellation error = %v, want context.Canceled", err)
	}

	pressure := catalog.Episode{FeedID: 1, GUID: "pressure", Enclosure: catalog.Enclosure{URL: server.URL + "/pressure", Type: "audio/ogg", Length: 6}}
	pressureMedia, _, err := operations.AcquireEpisode(context.Background(), client, pressure, staging, nil, nil)
	if err != nil {
		t.Fatalf("cache-pressure acquisition after cancelled plan: %v", err)
	}
	if err := os.Remove(pressureMedia.Path); err != nil {
		t.Fatal(err)
	}
	candidate, found, err := operations.ProbeCache(context.Background(), seed)
	if err != nil {
		t.Fatalf("ProbeCache() after cancellation: %v", err)
	}
	if found {
		operations.ReleaseCacheCandidate(seed, candidate)
		t.Fatal("cancelled plan left its candidate protected from eviction")
	}
}
