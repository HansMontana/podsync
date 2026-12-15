package mediaops

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/download"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestDownloadEpisodeReportsUnsupportedMedia(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video"))
	}))
	defer server.Close()

	result, unsupported, err := New().DownloadEpisode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL}}, t.TempDir())
	if result.Path != "" || !unsupported || !errors.Is(err, download.ErrUnsupportedMedia) {
		t.Fatalf("got result=%+v unsupported=%v error=%v", result, unsupported, err)
	}
}

func TestDownloadEpisodeUsesConfiguredLimit(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	result, unsupported, err := NewWithMaxDownloadSize(4).DownloadEpisode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}, t.TempDir())
	if result.Path != "" || unsupported || !errors.Is(err, download.ErrDownloadTooLarge) {
		t.Fatalf("got result=%+v unsupported=%v error=%v", result, unsupported, err)
	}
}

func TestAcquireEpisodeReportsCacheAndNetworkPhases(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()
	episode := catalog.Episode{Title: "Episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg", Length: 5}}
	operations := NewWithHostCache(1024, false, t.TempDir(), 1024, nil)
	staging := t.TempDir()
	var events []deviceport.MediaAcquisitionEvent

	fresh, _, err := operations.AcquireEpisode(context.Background(), server.Client(), episode, staging, nil, func(event deviceport.MediaAcquisitionEvent) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Stage != deviceport.MediaAcquisitionDownloadStarted || events[1].Stage != deviceport.MediaAcquisitionDownloadProgress || events[1].Bytes != 5 || events[1].TotalBytes != 5 || events[2].Stage != deviceport.MediaAcquisitionDownloadCompleted || events[2].Err != nil {
		t.Fatalf("network acquisition events = %+v", events)
	}
	_ = os.Remove(fresh.Path)

	candidate, found, err := operations.ProbeCache(context.Background(), episode)
	if err != nil || !found {
		t.Fatalf("ProbeCache() found=%v error=%v", found, err)
	}
	events = nil
	cached, _, err := operations.AcquireEpisode(context.Background(), server.Client(), episode, staging, &candidate, func(event deviceport.MediaAcquisitionEvent) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Stage != deviceport.MediaAcquisitionCacheStarted || events[1].Stage != deviceport.MediaAcquisitionCacheCompleted || events[1].Err != nil {
		t.Fatalf("cache acquisition events = %+v", events)
	}
	_ = os.Remove(cached.Path)
}

func TestDownloadEpisodeRejectsUnrequestedPartialResponseWithoutCachingAndCanRetry(t *testing.T) {
	var complete atomic.Bool
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Range") != "" {
			t.Errorf("unexpected Range request: %q", r.Header.Get("Range"))
		}
		w.Header().Set("Content-Type", "audio/ogg")
		if !complete.Load() {
			w.Header().Set("Content-Range", "bytes 0-12/100")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("partial audio"))
			return
		}
		_, _ = w.Write([]byte("complete audio"))
	}))
	defer server.Close()

	episode := catalog.Episode{Title: "Episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg", Length: 13}}
	operations := NewWithHostCache(1024, false, t.TempDir(), 1024, nil)
	staging := t.TempDir()
	result, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, staging)
	if result.Path != "" || unsupported || err == nil || !strings.Contains(err.Error(), "206 Partial Content") {
		t.Fatalf("partial DownloadEpisode() = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
	if entries, readErr := os.ReadDir(staging); readErr != nil || len(entries) != 0 {
		t.Fatalf("staging after rejected response = %v, error=%v", entries, readErr)
	}
	if _, found, probeErr := operations.ProbeCache(context.Background(), episode); probeErr != nil || found {
		t.Fatalf("cache after rejected response found=%v error=%v, want no candidate", found, probeErr)
	}

	complete.Store(true)
	retry, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, staging)
	if err != nil || unsupported || retry.Source != deviceport.MediaSourceNetwork {
		t.Fatalf("complete retry = %+v, unsupported=%v, error=%v", retry, unsupported, err)
	}
	if data, readErr := os.ReadFile(retry.Path); readErr != nil || string(data) != "complete audio" {
		t.Fatalf("retry media = %q, error=%v", data, readErr)
	}
	if _, found, probeErr := operations.ProbeCache(context.Background(), episode); probeErr != nil || !found {
		t.Fatalf("cache after complete retry found=%v error=%v, want candidate", found, probeErr)
	}
	if requests.Load() != 2 {
		t.Fatalf("media requests = %d, want rejected response and successful retry", requests.Load())
	}
}

func TestOperationsComposeMetadataAdapters(t *testing.T) {
	path := t.TempDir() + "/episode.mp3"
	if err := os.WriteFile(path, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	episode := catalog.Episode{Title: "Episode"}
	changed, err := New().NormalizeMP3(context.Background(), path, "Podcast", episode)
	if err != nil || !changed {
		t.Fatalf("NormalizeMP3() changed=%v error=%v", changed, err)
	}
	needs, err := New().NeedsNormalization(path, episode)
	if err != nil || needs {
		t.Fatalf("NeedsNormalization() needs=%v error=%v", needs, err)
	}
}

func TestDownloadEpisodeReusesVerifiedOriginalFromHostCache(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("original audio"))
	}))
	defer server.Close()

	episode := catalog.Episode{Title: "Episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg", Length: 14}}
	cacheDirectory := t.TempDir()
	var warnings []string
	operations := NewWithHostCache(1024, false, cacheDirectory, 1024, func(message string) {
		warnings = append(warnings, message)
	})
	first, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if err != nil || unsupported {
		t.Fatalf("first DownloadEpisode() = %+v, unsupported=%v, error=%v", first, unsupported, err)
	}
	if first.Source != deviceport.MediaSourceNetwork {
		t.Fatalf("first media source = %q, want network", first.Source)
	}
	if err := os.WriteFile(first.Path, []byte("normalized audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if err != nil || unsupported {
		t.Fatalf("cached DownloadEpisode() = %+v, unsupported=%v, error=%v", second, unsupported, err)
	}
	if second.Source != deviceport.MediaSourceCache {
		t.Fatalf("cached media source = %q, want cache", second.Source)
	}
	if data, err := os.ReadFile(second.Path); err != nil || string(data) != "original audio" {
		t.Fatalf("cached source = %q, error=%v; want unmodified original", data, err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("media requests = %d, want one", got)
	}
	if len(warnings) != 0 {
		t.Fatalf("cache warnings = %v, want none", warnings)
	}
}

func TestPlannedCacheCandidateFallsBackToNetworkWhenEntryDisappears(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("fresh"))
	}))
	defer server.Close()

	episode := catalog.Episode{Title: "Episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg", Length: 5}}
	cacheDirectory := t.TempDir()
	var warnings []string
	operations := NewWithHostCache(1024, false, cacheDirectory, 1024, func(message string) {
		warnings = append(warnings, message)
	})
	first, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if err != nil || unsupported || first.Source != deviceport.MediaSourceNetwork {
		t.Fatalf("initial download = %+v, unsupported=%v, error=%v", first, unsupported, err)
	}
	candidate, found, err := operations.ProbeCache(context.Background(), episode)
	if err != nil || !found {
		t.Fatalf("ProbeCache() = %+v, found=%v, error=%v; want candidate", candidate, found, err)
	}
	entries, err := os.ReadDir(cacheDirectory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".media" || filepath.Ext(entry.Name()) == ".json" {
			if err := os.Remove(filepath.Join(cacheDirectory, entry.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}

	staging := t.TempDir()
	result, unsupported, err := operations.AcquireEpisode(context.Background(), server.Client(), episode, staging, &candidate, nil)
	if err != nil || unsupported || result.Source != deviceport.MediaSourceNetwork {
		t.Fatalf("candidate fallback = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
	if requests.Load() != 2 {
		t.Fatalf("network requests = %d, want initial and fallback downloads", requests.Load())
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "downloading fresh") {
		t.Fatalf("cache warnings = %v, want one stale-candidate fallback warning", warnings)
	}
	if entries, err := os.ReadDir(staging); err != nil || len(entries) != 1 {
		t.Fatalf("staging after fallback = %v, error=%v; want only fresh media", entries, err)
	}
}

func TestCacheStagingInfrastructureFailureDoesNotTriggerRedownload(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("fresh"))
	}))
	defer server.Close()

	episode := catalog.Episode{Title: "Episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg", Length: 5}}
	operations := NewWithHostCache(1024, false, t.TempDir(), 1024, nil)
	first, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if err != nil || unsupported {
		t.Fatalf("initial download = %+v, unsupported=%v, error=%v", first, unsupported, err)
	}
	candidate, found, err := operations.ProbeCache(context.Background(), episode)
	if err != nil || !found {
		t.Fatalf("ProbeCache() found=%v error=%v", found, err)
	}
	stagingFile := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(stagingFile, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := operations.AcquireEpisode(context.Background(), server.Client(), episode, stagingFile, &candidate, nil); err == nil {
		t.Fatal("AcquireEpisode() recovered from a host staging error")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("network requests after staging failure = %d, want initial request only", got)
	}
}

func TestCachePathFailureFallsBackToNetworkDownload(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("fresh"))
	}))
	defer server.Close()

	episode := catalog.Episode{Title: "Episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg", Length: 5}}
	cacheDirectory := filepath.Join(t.TempDir(), "cache")
	var warnings []string
	operations := NewWithHostCache(1024, false, cacheDirectory, 1024, func(message string) {
		warnings = append(warnings, message)
	})
	first, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if err != nil || unsupported {
		t.Fatalf("initial download = %+v, unsupported=%v, error=%v", first, unsupported, err)
	}
	candidate, found, err := operations.ProbeCache(context.Background(), episode)
	if err != nil || !found {
		t.Fatalf("ProbeCache() found=%v error=%v; want candidate", found, err)
	}
	if err := os.Rename(cacheDirectory, cacheDirectory+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cacheDirectory, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}

	staging := t.TempDir()
	result, unsupported, err := operations.AcquireEpisode(context.Background(), server.Client(), episode, staging, &candidate, nil)
	if err != nil || unsupported || result.Source != deviceport.MediaSourceNetwork {
		t.Fatalf("cache path fallback = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
	if requests.Load() != 2 {
		t.Fatalf("network requests = %d, want initial request and fallback", requests.Load())
	}
	entries, err := os.ReadDir(staging)
	if err != nil || len(entries) != 1 {
		t.Fatalf("staging after fallback = %v, error=%v; want one fresh media file", entries, err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "downloading fresh") {
		t.Fatalf("cache warnings = %v, want one recoverable cache warning", warnings)
	}
}

func TestCorruptHostCacheFallsBackToFreshDownload(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	episode := catalog.Episode{Title: "Episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg", Length: 5}}
	cacheDirectory := t.TempDir()
	var warnings []string
	operations := NewWithHostCache(1024, false, cacheDirectory, 1024, func(message string) {
		warnings = append(warnings, message)
	})
	if _, _, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(cacheDirectory)
	if err != nil {
		t.Fatal(err)
	}
	var mediaPath string
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".media" {
			mediaPath = filepath.Join(cacheDirectory, entry.Name())
			break
		}
	}
	if mediaPath == "" {
		t.Fatalf("no cached media in %s", cacheDirectory)
	}
	if err := os.WriteFile(mediaPath, []byte("xxxxx"), 0o600); err != nil {
		t.Fatal(err)
	}
	staging := t.TempDir()
	result, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, staging)
	if err != nil || unsupported {
		t.Fatalf("fallback DownloadEpisode() = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
	if data, err := os.ReadFile(result.Path); err != nil || string(data) != "audio" {
		t.Fatalf("fresh download = %q, error=%v", data, err)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("media requests = %d, want fresh retry after corruption", got)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "downloading fresh") {
		t.Fatalf("cache warnings = %v, want one fresh-download warning", warnings)
	}
	if entries, err := os.ReadDir(staging); err != nil || len(entries) != 1 {
		t.Fatalf("staging files after corrupt-entry fallback = %v, error=%v; want only fresh download", entries, err)
	}
}

func TestDownloadLargerThanCacheCapacityStillSucceeds(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	cacheDirectory := t.TempDir()
	result, unsupported, err := NewWithHostCache(1024, false, cacheDirectory, 4, nil).DownloadEpisode(
		context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg", Length: 5}}, t.TempDir(),
	)
	if err != nil || unsupported || result.Path == "" {
		t.Fatalf("DownloadEpisode() = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
	entries, err := os.ReadDir(cacheDirectory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".media" {
			t.Fatalf("oversized-for-cache episode was retained: %v", entries)
		}
	}
}
