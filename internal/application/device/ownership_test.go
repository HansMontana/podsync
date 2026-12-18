package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestEpisodesRejectsUnmanagedGeneratedMediaWithoutAdoptingIt(t *testing.T) {
	for _, logicalID := range []string{"feed-1", "news"} {
		t.Run(logicalID, func(t *testing.T) {
			root := t.TempDir()
			resolver := media.Resolver{1: logicalID}
			current := catalog.Episode{
				FeedID: 1,
				GUID:   "episode-guid",
				Title:  "Episode",
				Enclosure: catalog.Enclosure{
					URL:  "https://example.com/episode.mp3",
					Type: "audio/mpeg",
				},
			}
			relative := resolver.RelativePathFor(current)
			destination := filepath.Join(root, filepath.FromSlash(relative))
			if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(destination, []byte("user media"), 0o644); err != nil {
				t.Fatal(err)
			}
			playlists := []PlaylistFile{{Relative: "Podsync/managed-files.txt", Content: []byte(relative + "\n")}}
			options := EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}

			for attempt := 0; attempt < 2; attempt++ {
				managed, err := (devicefs.Layout{Root: root}).LoadManagedPaths()
				if err != nil {
					t.Fatal(err)
				}
				err = Episodes(context.Background(), nil, t.TempDir(), root, []catalog.Episode{current}, playlists, managed, resolver, options)
				if err == nil || !strings.Contains(err.Error(), relative) || !strings.Contains(err.Error(), "unmanaged") {
					t.Fatalf("sync attempt %d error = %v, want actionable unmanaged-path conflict for %q", attempt+1, err, relative)
				}
				content, readErr := os.ReadFile(destination)
				if readErr != nil || string(content) != "user media" {
					t.Fatalf("unmanaged media after attempt %d = %q, read error = %v", attempt+1, content, readErr)
				}
				if pending, loadErr := (devicefs.Layout{Root: root}).LoadPendingManagedPaths(); loadErr != nil || containsPath(pending, relative) {
					t.Fatalf("attempt %d left conflicting pending ownership %v, error %v", attempt+1, pending, loadErr)
				}
				if committed, loadErr := (devicefs.Layout{Root: root}).LoadCommittedManagedPaths(); loadErr != nil || containsPath(committed, relative) {
					t.Fatalf("attempt %d adopted conflicting media in committed manifest %v, error %v", attempt+1, committed, loadErr)
				}
			}
		})
	}
}

func TestPendingIntentDoesNotAdoptFileAppearingAfterENOSPC(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("podsync media"))
	}))
	defer server.Close()

	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	episode := catalog.Episode{FeedID: 1, GUID: "pending-collision", Title: "Episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg"}}
	relative := resolver.RelativePathFor(episode)
	playlists := []PlaylistFile{{Relative: "Podsync/managed-files.txt", Content: []byte(relative + "\n")}}
	err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{episode}, playlists, nil, resolver, EpisodeSyncOptions{
		MediaOps: realMediaOperations(),
		Files:    &noSpaceFilePlan{DeviceFiles: realDeviceFiles()},
	})
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("first sync error = %v, want ENOSPC", err)
	}
	layout := devicefs.Layout{Root: root}
	if err := layout.SavePendingManagedPaths([]string{relative}); err != nil {
		t.Fatal(err)
	}

	destination := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("unrelated user file"), 0o644); err != nil {
		t.Fatal(err)
	}

	managed, err := layout.LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	err = Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{episode}, playlists, managed, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()})
	var collision *deviceport.UnmanagedMediaDestinationError
	if !errors.As(err, &collision) || collision.Relative != relative {
		t.Fatalf("retry error = %v, want unmanaged collision at %q", err, relative)
	}
	if content, readErr := os.ReadFile(destination); readErr != nil || string(content) != "unrelated user file" {
		t.Fatalf("unrelated destination = %q, read error = %v", content, readErr)
	}
	committed, err := layout.LoadCommittedManagedPaths()
	if err != nil || containsPath(committed, relative) {
		t.Fatalf("committed paths = %v, want no ownership of %q; error = %v", committed, relative, err)
	}
	if requests != 1 {
		t.Fatalf("download requests = %d, want no download after collision", requests)
	}
	pending, err := layout.LoadPendingManagedPaths()
	if err != nil || !containsPath(pending, relative) {
		t.Fatalf("legacy pending intent changed after refusal: %v, error %v", pending, err)
	}
	if err := Episodes(context.Background(), server.Client(), t.TempDir(), root, nil, []PlaylistFile{{Relative: "Podsync/managed-files.txt"}}, managed, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}); err != nil {
		t.Fatalf("empty reconciliation failed: %v", err)
	}
	if content, readErr := os.ReadFile(destination); readErr != nil || string(content) != "unrelated user file" {
		t.Fatalf("reconciliation deleted or replaced pending-only destination = %q, read error = %v", content, readErr)
	}
}

func TestPublishedMediaIsNotAdoptedWhenOwnershipCheckpointFails(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("complete media"))
	}))
	defer server.Close()

	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	episode := catalog.Episode{FeedID: 1, GUID: "checkpoint-failure", Title: "Episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg"}}
	relative := resolver.RelativePathFor(episode)
	files := &failCommittedManagedSaveAt{DeviceFiles: realDeviceFiles(), failAt: 1}
	err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{episode}, nil, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files})
	if !errors.Is(err, errInjectedOwnershipSave) {
		t.Fatalf("first sync error = %v, want injected ownership persistence error", err)
	}
	destination := filepath.Join(root, filepath.FromSlash(relative))
	if content, readErr := os.ReadFile(destination); readErr != nil || string(content) != "complete media" {
		t.Fatalf("published media = %q, read error = %v", content, readErr)
	}
	layout := devicefs.Layout{Root: root}
	committed, err := layout.LoadCommittedManagedPaths()
	if err != nil || containsPath(committed, relative) {
		t.Fatalf("ownership checkpoint unexpectedly committed %v, error %v", committed, err)
	}

	managed, err := layout.LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	err = Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{episode}, nil, managed, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()})
	var collision *deviceport.UnmanagedMediaDestinationError
	if !errors.As(err, &collision) || collision.Relative != relative {
		t.Fatalf("retry error = %v, want conservative collision at %q", err, relative)
	}
	if content, readErr := os.ReadFile(destination); readErr != nil || string(content) != "complete media" {
		t.Fatalf("unrecorded publication changed on retry = %q, read error = %v", content, readErr)
	}
	if requests != 1 {
		t.Fatalf("download requests = %d, want no retry download after ambiguous publication", requests)
	}
}

func TestOwnershipCheckpointBoundsUnrecordedPublicationsToOneGroup(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("grouped media"))
	}))
	defer server.Close()

	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	episodes := make([]catalog.Episode, 2*mediaOwnershipCheckpointSize)
	for i := range episodes {
		episodes[i] = catalog.Episode{
			FeedID: 1,
			GUID:   fmt.Sprintf("checkpoint-%02d", i),
			Title:  fmt.Sprintf("Episode %02d", i),
			Enclosure: catalog.Enclosure{
				URL:  server.URL,
				Type: "audio/ogg",
			},
		}
	}
	files := &failCommittedManagedSaveAt{DeviceFiles: realDeviceFiles(), failAt: 2}
	err := Episodes(context.Background(), server.Client(), t.TempDir(), root, episodes, nil, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files})
	if !errors.Is(err, errInjectedOwnershipSave) {
		t.Fatalf("sync error = %v, want failure at the second ownership checkpoint", err)
	}

	layout := devicefs.Layout{Root: root}
	committed, err := layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(committed) != mediaOwnershipCheckpointSize {
		t.Fatalf("committed paths after checkpoint failure = %d, want %d", len(committed), mediaOwnershipCheckpointSize)
	}
	managed := make(map[string]struct{}, len(committed))
	for _, relative := range committed {
		managed[relative] = struct{}{}
	}
	unrecorded := 0
	for _, episode := range episodes {
		relative := resolver.RelativePathFor(episode)
		if _, owned := managed[relative]; owned {
			continue
		}
		unrecorded++
		if content, readErr := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative))); readErr != nil || string(content) != "grouped media" {
			t.Fatalf("unrecorded published media %q = %q, read error %v", relative, content, readErr)
		}
	}
	if unrecorded != mediaOwnershipCheckpointSize {
		t.Fatalf("unrecorded media count = %d, want at most one %d-file checkpoint group", unrecorded, mediaOwnershipCheckpointSize)
	}

	err = Episodes(context.Background(), server.Client(), t.TempDir(), root, episodes, nil, committed, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()})
	var collision *deviceport.UnmanagedMediaDestinationError
	if !errors.As(err, &collision) {
		t.Fatalf("retry error = %v, want conservative refusal for uncheckpointed media", err)
	}
}

type failCommittedManagedSaveAt struct {
	DeviceFiles
	calls  int
	failAt int
}

func (files *failCommittedManagedSaveAt) SaveCommittedManagedPaths(root string, paths []string) error {
	files.calls++
	if files.calls == files.failAt {
		return errInjectedOwnershipSave
	}
	return files.DeviceFiles.SaveCommittedManagedPaths(root, paths)
}

var errInjectedOwnershipSave = errors.New("injected committed ownership save failure")

func TestEpisodesRejectsUnmanagedActualOutputDestination(t *testing.T) {
	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	current := catalog.Episode{
		FeedID: 1,
		GUID:   "converted-episode",
		Title:  "Converted episode",
		Enclosure: catalog.Enclosure{
			URL:  "https://example.com/episode.mp3",
			Type: "audio/mpeg",
		},
	}
	sourcePath := resolver.RelativePathFor(current)
	actualPath := strings.TrimSuffix(sourcePath, ".mp3") + ".m4a"
	destination := filepath.Join(root, filepath.FromSlash(actualPath))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("user m4a"), 0o644); err != nil {
		t.Fatal(err)
	}
	operations := &fixedM4AMediaOperations{}
	options := EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}
	playlists := []PlaylistFile{{Relative: "Podsync/managed-files.txt", Content: []byte(sourcePath + "\n")}}

	err := Episodes(context.Background(), nil, t.TempDir(), root, []catalog.Episode{current}, playlists, nil, resolver, options)
	if err == nil || !strings.Contains(err.Error(), actualPath) || !strings.Contains(err.Error(), "unmanaged") {
		t.Fatalf("Episodes() error = %v, want unmanaged actual-output conflict for %q", err, actualPath)
	}
	if operations.downloads != 1 {
		t.Fatalf("media acquisitions = %d, want one before the actual output path is known", operations.downloads)
	}
	if content, readErr := os.ReadFile(destination); readErr != nil || string(content) != "user m4a" {
		t.Fatalf("unmanaged actual output = %q, read error = %v", content, readErr)
	}
	if pending, loadErr := (devicefs.Layout{Root: root}).LoadPendingManagedPaths(); loadErr != nil || containsPath(pending, actualPath) {
		t.Fatalf("rejected actual output left pending ownership %v, error %v", pending, loadErr)
	}
	if committed, loadErr := (devicefs.Layout{Root: root}).LoadCommittedManagedPaths(); loadErr != nil || containsPath(committed, actualPath) {
		t.Fatalf("rejected actual output was adopted in committed manifest %v, error %v", committed, loadErr)
	}
}

func TestLateOutputCollisionDoesNotLeavePendingOwnership(t *testing.T) {
	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	current := catalog.Episode{
		FeedID: 1,
		GUID:   "late-collision",
		Title:  "Late collision",
		Enclosure: catalog.Enclosure{
			URL:  "https://example.com/episode.mp3",
			Type: "audio/mpeg",
		},
	}
	sourcePath := resolver.RelativePathFor(current)
	actualPath := strings.TrimSuffix(sourcePath, ".mp3") + ".m4a"
	destination := filepath.Join(root, filepath.FromSlash(actualPath))
	operations := &fixedM4AMediaOperations{}
	options := EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}
	options.BeforeFilePlan = func() error {
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return err
		}
		return os.WriteFile(destination, []byte("user media appeared during preparation"), 0o644)
	}

	err := Episodes(context.Background(), nil, t.TempDir(), root, []catalog.Episode{current}, nil, nil, resolver, options)
	if err == nil || !strings.Contains(err.Error(), actualPath) || !strings.Contains(err.Error(), "unmanaged") {
		t.Fatalf("Episodes() error = %v, want late unmanaged-output conflict for %q", err, actualPath)
	}
	if content, readErr := os.ReadFile(destination); readErr != nil || string(content) != "user media appeared during preparation" {
		t.Fatalf("late unmanaged media = %q, read error = %v", content, readErr)
	}
	if pending, loadErr := (devicefs.Layout{Root: root}).LoadPendingManagedPaths(); loadErr != nil || containsPath(pending, actualPath) {
		t.Fatalf("late collision left pending ownership %v, error %v", pending, loadErr)
	}

	options.BeforeFilePlan = nil
	err = Episodes(context.Background(), nil, t.TempDir(), root, []catalog.Episode{current}, nil, nil, resolver, options)
	if err == nil || !strings.Contains(err.Error(), actualPath) || !strings.Contains(err.Error(), "unmanaged") {
		t.Fatalf("retry after rejected late collision error = %v, want same unmanaged-output conflict", err)
	}
	if content, readErr := os.ReadFile(destination); readErr != nil || string(content) != "user media appeared during preparation" {
		t.Fatalf("unmanaged media after retry = %q, read error = %v", content, readErr)
	}
	if pending, loadErr := (devicefs.Layout{Root: root}).LoadPendingManagedPaths(); loadErr != nil || containsPath(pending, actualPath) {
		t.Fatalf("retry left pending ownership %v, error %v", pending, loadErr)
	}
}

func TestCachedMediaCannotReplaceUnmanagedActualDestination(t *testing.T) {
	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	current := catalog.Episode{
		FeedID: 1,
		GUID:   "cached-collision",
		Title:  "Cached collision",
		Enclosure: catalog.Enclosure{
			URL:  "https://example.com/episode.mp3",
			Type: "audio/mpeg",
		},
	}
	sourcePath := resolver.RelativePathFor(current)
	actualPath := strings.TrimSuffix(sourcePath, ".mp3") + ".m4a"
	destination := filepath.Join(root, filepath.FromSlash(actualPath))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("user m4a"), 0o644); err != nil {
		t.Fatal(err)
	}
	operations := &cachedM4AMediaOperations{fixedM4AMediaOperations: &fixedM4AMediaOperations{}}
	var acquisitionSource deviceport.MediaSource
	options := EpisodeSyncOptions{
		MediaOps: operations,
		Files:    realDeviceFiles(),
		ReportPreparation: func(event PreparationEvent) {
			if event.Stage == PreparationAcquired {
				acquisitionSource = event.Source
			}
		},
	}
	err := Episodes(context.Background(), nil, t.TempDir(), root, []catalog.Episode{current}, nil, nil, resolver, options)
	if err == nil || !strings.Contains(err.Error(), actualPath) || !strings.Contains(err.Error(), "unmanaged") {
		t.Fatalf("Episodes() error = %v, want cached unmanaged-output conflict for %q", err, actualPath)
	}
	if acquisitionSource != deviceport.MediaSourceCache {
		t.Fatalf("acquisition source = %q, want cache", acquisitionSource)
	}
	if content, readErr := os.ReadFile(destination); readErr != nil || string(content) != "user m4a" {
		t.Fatalf("unmanaged cached destination = %q, read error = %v", content, readErr)
	}
	if pending, loadErr := (devicefs.Layout{Root: root}).LoadPendingManagedPaths(); loadErr != nil || containsPath(pending, actualPath) {
		t.Fatalf("cached collision left pending ownership %v, error %v", pending, loadErr)
	}
}

type cachedM4AMediaOperations struct {
	*fixedM4AMediaOperations
}

func (*cachedM4AMediaOperations) ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	return deviceport.CachedMediaCandidate{}, true, nil
}

func (operations *cachedM4AMediaOperations) AcquireEpisode(ctx context.Context, client *http.Client, current catalog.Episode, staging string, _ *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	media, unsupported, err := operations.fixedM4AMediaOperations.DownloadEpisode(ctx, client, current, staging)
	media.Source = deviceport.MediaSourceCache
	return media, unsupported, err
}
