package device

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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
