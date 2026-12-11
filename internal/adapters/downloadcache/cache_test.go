package downloadcache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"golang.org/x/sys/unix"
)

func TestCacheStoresOriginalMediaAndReturnsVerifiedCopy(t *testing.T) {
	root := t.TempDir()
	cache := New(root, 1024)
	episode := testEpisode("https://example.com/episode.mp3", "audio/mpeg", 5)
	source := filepath.Join(t.TempDir(), "source.mp3")
	if err := os.WriteFile(source, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stored, err := cache.Store(context.Background(), episode, source, false); err != nil || !stored {
		t.Fatalf("Store() = %v, %v; want stored", stored, err)
	}

	staging := t.TempDir()
	path, video, hit, err := cache.Load(context.Background(), episode, staging)
	if err != nil || !hit || video {
		t.Fatalf("Load() = %q, video=%v, hit=%v, error=%v", path, video, hit, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "audio" {
		t.Fatalf("cached copy = %q, error=%v", data, err)
	}
	if err := os.WriteFile(path, []byte("processed"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, _, hit, err = cache.Load(context.Background(), episode, staging)
	if err != nil || !hit {
		t.Fatalf("second Load() = %q, hit=%v, error=%v", path, hit, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "audio" {
		t.Fatalf("second cached copy = %q, error=%v; want original bytes", data, err)
	}
}

func TestConcurrentCandidateLoadsSerializeWithinOneCacheInstance(t *testing.T) {
	cache := New(t.TempDir(), 1024)
	episode := testEpisode("https://example.com/concurrent", "audio/ogg", 5)
	storeTestMedia(t, cache, episode, "audio")
	candidates := make([]deviceport.CachedMediaCandidate, 2)
	for index := range candidates {
		candidate, found, err := cache.Probe(context.Background(), episode)
		if err != nil || !found {
			t.Fatalf("Probe() found=%v error=%v", found, err)
		}
		candidates[index] = candidate
	}

	staging := t.TempDir()
	var workers sync.WaitGroup
	results := make(chan error, 2)
	for index := range 2 {
		workers.Add(1)
		go func(candidate deviceport.CachedMediaCandidate) {
			defer workers.Done()
			path, _, err := cache.LoadCandidate(context.Background(), episode, candidate, staging)
			if err != nil {
				results <- err
				return
			}
			data, err := os.ReadFile(path)
			if err == nil && string(data) != "audio" {
				err = errors.New("retrieved cache content changed")
			}
			if removeErr := os.Remove(path); err == nil {
				err = removeErr
			}
			results <- err
		}(candidates[index])
	}
	workers.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Errorf("concurrent cache retrieval failed: %v", err)
		}
	}
}

func TestCacheOperationWaitCanBeCancelled(t *testing.T) {
	cache := New(t.TempDir(), 1024)
	cache.operation <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.acquireContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("acquireContext() error = %v, want context.Canceled", err)
	}
	<-cache.operation
}

func TestProbeReturnsOnlyACandidateAndRetrievalStillVerifiesChecksum(t *testing.T) {
	cache := New(t.TempDir(), 1024)
	episode := testEpisode("https://example.com/candidate", "audio/ogg", 5)
	storeTestMedia(t, cache, episode, "audio")

	candidate, found, err := cache.Probe(context.Background(), episode)
	if err != nil || !found || candidate.Size != 5 || candidate.Token == "" {
		t.Fatalf("Probe() = %+v, found=%v, error=%v; want candidate", candidate, found, err)
	}
	mediaPath, _ := cache.entryPaths(episode)
	if err := os.WriteFile(mediaPath, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}

	staging := t.TempDir()
	if path, _, err := cache.LoadCandidate(context.Background(), episode, candidate, staging); err == nil || path != "" {
		t.Fatalf("LoadCandidate() = %q, error=%v; want checksum failure", path, err)
	}
	entries, err := os.ReadDir(staging)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging entries after corrupt candidate retrieval = %v, error=%v", entries, err)
	}
}

func TestStaleCandidateDoesNotInvalidateReplacedEntry(t *testing.T) {
	cache := New(t.TempDir(), 1024)
	episode := testEpisode("https://example.com/replaced", "audio/ogg", 5)
	storeTestMedia(t, cache, episode, "first")
	stale, found, err := cache.Probe(context.Background(), episode)
	if err != nil || !found {
		t.Fatalf("initial Probe() = %+v, found=%v, error=%v", stale, found, err)
	}
	cache.ReleaseCandidate(episode, stale.LeaseID)
	storeTestMedia(t, cache, episode, "other")
	current, found, err := cache.Probe(context.Background(), episode)
	if err != nil || !found {
		t.Fatalf("replacement Probe() = %+v, found=%v, error=%v", current, found, err)
	}

	if _, _, err := cache.LoadCandidate(context.Background(), episode, stale, t.TempDir()); err == nil {
		t.Fatal("LoadCandidate() accepted a stale candidate after entry replacement")
	}
	pressure := filepath.Join(t.TempDir(), "pressure")
	if err := os.WriteFile(pressure, make([]byte, 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Store(context.Background(), testEpisode("https://example.com/pressure", "audio/ogg", 1024), pressure, false); err == nil {
		t.Fatal("stale candidate load released the replacement candidate's protection")
	}
	path, _, err := cache.LoadCandidate(context.Background(), episode, current, t.TempDir())
	if err != nil {
		t.Fatalf("replacement candidate was invalidated by stale retrieval: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "other" {
		t.Fatalf("replacement media = %q, error=%v; want current entry", data, err)
	}
	if stored, err := cache.Store(context.Background(), testEpisode("https://example.com/pressure", "audio/ogg", 1024), pressure, false); err != nil || !stored {
		t.Fatalf("Store() after replacement candidate use = %v, %v; want stored", stored, err)
	}
}

func TestCacheKeyIncludesSourceDescriptor(t *testing.T) {
	cache := New(t.TempDir(), 1024)
	episode := testEpisode("https://example.com/episode.mp3", "audio/mpeg", 5)
	source := filepath.Join(t.TempDir(), "source.mp3")
	if err := os.WriteFile(source, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Store(context.Background(), episode, source, false); err != nil {
		t.Fatal(err)
	}
	for _, changed := range []catalog.Episode{
		testEpisode("https://example.com/other.mp3", "audio/mpeg", 5),
		testEpisode("https://example.com/episode.mp3", "audio/ogg", 5),
		testEpisode("https://example.com/episode.mp3", "audio/mpeg", 6),
	} {
		if path, _, hit, err := cache.Load(context.Background(), changed, t.TempDir()); err != nil || hit || path != "" {
			t.Fatalf("Load(changed source) = %q, hit=%v, error=%v; want miss", path, hit, err)
		}
	}
}

func TestCacheEvictsLeastRecentlyUsedMediaToStayWithinLimit(t *testing.T) {
	cache := New(t.TempDir(), 11)
	first := testEpisode("https://example.com/first", "audio/ogg", 5)
	second := testEpisode("https://example.com/second", "audio/ogg", 5)
	third := testEpisode("https://example.com/third", "audio/ogg", 5)
	storeTestMedia(t, cache, first, "first")
	storeTestMedia(t, cache, second, "second")
	firstPath, _ := cache.entryPaths(first)
	secondPath, _ := cache.entryPaths(second)
	oldest := time.Unix(1, 0)
	newer := oldest.Add(time.Second)
	if err := os.Chtimes(firstPath, oldest, oldest); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(secondPath, newer, newer); err != nil {
		t.Fatal(err)
	}
	if _, _, hit, err := cache.Load(context.Background(), first, t.TempDir()); err != nil || !hit {
		t.Fatalf("Load(first) before eviction = hit %v, error %v", hit, err)
	}
	storeTestMedia(t, cache, third, "third")

	if _, _, hit, err := cache.Load(context.Background(), first, t.TempDir()); err != nil || !hit {
		t.Fatalf("least-recently-used eviction removed first item: hit %v, error %v", hit, err)
	}
	if _, _, hit, err := cache.Load(context.Background(), second, t.TempDir()); err != nil || hit {
		t.Fatalf("second item after eviction = hit %v, error %v; want miss", hit, err)
	}
	if _, _, hit, err := cache.Load(context.Background(), third, t.TempDir()); err != nil || !hit {
		t.Fatalf("Load(third) = hit %v, error %v", hit, err)
	}
	if got := cacheMediaSize(t, cache.directory); got > cache.maxBytes {
		t.Fatalf("cached media size = %d, exceeds limit %d", got, cache.maxBytes)
	}
}

func TestStorePreservesPreviouslyProbedCandidateDuringEviction(t *testing.T) {
	cache := New(t.TempDir(), 10)
	candidateEpisodes := []catalog.Episode{
		testEpisode("https://example.com/first-candidate", "audio/ogg", 5),
		testEpisode("https://example.com/second-candidate", "audio/ogg", 6),
	}
	candidates := make([]deviceport.CachedMediaCandidate, len(candidateEpisodes))
	for index, episode := range candidateEpisodes {
		contents := []string{"first", "other"}[index]
		storeTestMedia(t, cache, episode, contents)
		candidate, found, err := cache.Probe(context.Background(), episode)
		if err != nil || !found {
			t.Fatalf("Probe(%q) found=%v error=%v; want candidate", episode.Enclosure.URL, found, err)
		}
		candidates[index] = candidate
	}

	newEpisode := testEpisode("https://example.com/new", "audio/ogg", 5)
	source := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(source, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Store(context.Background(), newEpisode, source, false); err == nil {
		t.Fatal("Store() succeeded by evicting the probed candidate")
	}

	for index, episode := range candidateEpisodes {
		path, _, err := cache.LoadCandidate(context.Background(), episode, candidates[index], t.TempDir())
		if err != nil {
			t.Fatalf("LoadCandidate(%q) lost the protected entry: %v", episode.Enclosure.URL, err)
		}
		data, err := os.ReadFile(path)
		want := []string{"first", "other"}[index]
		if err != nil || string(data) != want {
			t.Fatalf("retrieved candidate = %q, error=%v; want %q", data, err, want)
		}
	}
}

func TestCandidateRemainsProtectedUntilEveryProbeIsConsumed(t *testing.T) {
	cache := New(t.TempDir(), 10)
	episode := testEpisode("https://example.com/repeated-candidate", "audio/ogg", 5)
	storeTestMedia(t, cache, episode, "first")
	first, found, err := cache.Probe(context.Background(), episode)
	if err != nil || !found {
		t.Fatalf("first Probe() found=%v error=%v", found, err)
	}
	second, found, err := cache.Probe(context.Background(), episode)
	if err != nil || !found {
		t.Fatalf("second Probe() found=%v error=%v", found, err)
	}
	if _, _, err := cache.LoadCandidate(context.Background(), episode, first, t.TempDir()); err != nil {
		t.Fatalf("first LoadCandidate() failed: %v", err)
	}
	if _, _, err := cache.LoadCandidate(context.Background(), episode, first, t.TempDir()); !errors.Is(err, ErrCandidateUnavailable) {
		t.Fatalf("reused probe lease error = %v, want ErrCandidateUnavailable", err)
	}

	newEpisode := testEpisode("https://example.com/pressure", "audio/ogg", 6)
	source := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(source, []byte("other!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Store(context.Background(), newEpisode, source, false); err == nil {
		t.Fatal("Store() evicted an entry with one outstanding candidate use")
	}

	path, _, err := cache.LoadCandidate(context.Background(), episode, second, t.TempDir())
	if err != nil {
		t.Fatalf("second LoadCandidate() lost the protected entry: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "first" {
		t.Fatalf("second candidate = %q, error=%v; want original contents", data, err)
	}
	if stored, err := cache.Store(context.Background(), newEpisode, source, false); err != nil || !stored {
		t.Fatalf("Store() after candidate uses were consumed = %v, %v; want stored", stored, err)
	}
}

func TestCacheDoesNotStoreMediaLargerThanCapacity(t *testing.T) {
	cache := New(t.TempDir(), 4)
	episode := testEpisode("https://example.com/large", "audio/ogg", 5)
	source := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(source, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stored, err := cache.Store(context.Background(), episode, source, false); err != nil || stored {
		t.Fatalf("Store(oversized) = %v, %v; want not stored without error", stored, err)
	}
	if _, _, hit, err := cache.Load(context.Background(), episode, t.TempDir()); err != nil || hit {
		t.Fatalf("Load(oversized) = hit %v, error %v; want miss", hit, err)
	}
}

func TestCacheCorruptionIsInvalidated(t *testing.T) {
	cache := New(t.TempDir(), 1024)
	episode := testEpisode("https://example.com/corrupt", "audio/ogg", 5)
	storeTestMedia(t, cache, episode, "audio")
	mediaPath, _ := cache.entryPaths(episode)
	if err := os.WriteFile(mediaPath, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, _, hit, err := cache.Load(context.Background(), episode, t.TempDir()); err == nil || hit || path != "" {
		t.Fatalf("Load(corrupt) = %q, hit=%v, error=%v; want invalid entry error", path, hit, err)
	}
	if _, err := os.Stat(mediaPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupt cache media remains: %v", err)
	}
}

func TestCacheLockContentionReturnsBusyForFallback(t *testing.T) {
	root := t.TempDir()
	cache := New(root, 1024)
	episode := testEpisode("https://example.com/locked", "audio/ogg", 5)
	if _, _, _, err := cache.Load(context.Background(), episode, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(root, lockFilename), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	if _, _, _, err := cache.Load(context.Background(), episode, t.TempDir()); !errors.Is(err, ErrBusy) {
		t.Fatalf("Load() error = %v, want ErrBusy", err)
	}
}

func testEpisode(url, contentType string, length int64) catalog.Episode {
	return catalog.Episode{Enclosure: catalog.Enclosure{URL: url, Type: contentType, Length: length}}
}

func storeTestMedia(t *testing.T, cache *Cache, episode catalog.Episode, contents string) {
	t.Helper()
	source := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(source, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	if stored, err := cache.Store(context.Background(), episode, source, false); err != nil || !stored {
		t.Fatalf("Store() = %v, %v", stored, err)
	}
}

func cacheMediaSize(t *testing.T, directory string) int64 {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".media" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		total += info.Size()
	}
	return total
}
