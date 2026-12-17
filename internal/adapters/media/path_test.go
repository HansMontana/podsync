package media

import (
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestRelativePathForKeepsIdentityHashWhenMetadataChanges(t *testing.T) {
	first := catalog.Episode{
		FeedID:    7,
		GUID:      "episode-1",
		Title:     "Original title",
		Enclosure: catalog.Enclosure{URL: "https://example.com/episode.mp3", Type: "audio/mpeg"},
	}
	second := first
	second.Title = "Corrected title"
	resolver := Resolver{7: "podcast"}
	firstPath := resolver.RelativePathFor(first)
	secondPath := resolver.RelativePathFor(second)
	firstHash := firstPath[strings.LastIndex(firstPath, " -- "):]
	secondHash := secondPath[strings.LastIndex(secondPath, " -- "):]
	if firstHash != secondHash {
		t.Fatalf("metadata changes changed the identity hash: %q != %q", firstHash, secondHash)
	}
}

func TestIdentityHashFromRelativePath(t *testing.T) {
	episodeValue := catalog.Episode{FeedID: 7, GUID: "episode-1"}
	relative := (Resolver{7: "podcast"}).RelativePathFor(episodeValue)
	if got, want := IdentityHashFromRelativePath(relative), IdentityHash(episodeValue); got != want {
		t.Fatalf("IdentityHashFromRelativePath() = %q, want %q", got, want)
	}
	if got := IdentityHashFromRelativePath("Podcasts/old/legacy-file.mp3"); got != "" {
		t.Fatalf("IdentityHashFromRelativePath() for legacy path = %q, want empty", got)
	}
}

func TestRelativePathForDoesNotEscapeDeviceRoot(t *testing.T) {
	path := (Resolver{1: "podcast"}).RelativePathFor(catalog.Episode{FeedID: 1, GUID: "../../outside", Enclosure: catalog.Enclosure{URL: "https://example.com/file.mp3", Type: "audio/mpeg"}})
	if strings.HasPrefix(path, "../") || strings.Contains(path, "/../") {
		t.Fatalf("path escaped device root: %q", path)
	}
}

func TestRelativePathForUsesAudioExtension(t *testing.T) {
	path := (Resolver{1: "podcast"}).RelativePathFor(catalog.Episode{FeedID: 1, GUID: "episode", Enclosure: catalog.Enclosure{Type: "audio/ogg"}})
	if !strings.HasSuffix(path, ".ogg") {
		t.Fatalf("got path %q", path)
	}
}

func TestRelativePathForUsesFallbackForUnsafeURLExtension(t *testing.T) {
	path := (Resolver{1: "podcast"}).RelativePathFor(catalog.Episode{FeedID: 1, GUID: "episode", Enclosure: catalog.Enclosure{URL: "https://example.com/file.mp3:bad"}})
	if !strings.HasSuffix(path, ".audio") {
		t.Fatalf("got path %q", path)
	}
}

func TestRelativePathForUsesLogicalIDTitleDateAndHash(t *testing.T) {
	episodeValue := catalog.Episode{
		FeedID:      7,
		GUID:        "episode-1",
		Title:       "A/B: New Episode!",
		PublishedAt: time.Date(2026, 9, 20, 23, 0, 0, 0, time.FixedZone("test", 2*60*60)),
		Enclosure:   catalog.Enclosure{Type: "audio/mpeg"},
	}
	got := (Resolver{7: "welcome-to-night-vale"}).RelativePathFor(episodeValue)
	if !strings.HasPrefix(got, "Podcasts/welcome-to-night-vale/A B New Episode! - 2026-09-20 -- ") || !strings.HasSuffix(got, ".mp3") {
		t.Fatalf("got path %q", got)
	}
}

func TestValidatedLogicalFeedIDProducesManagedMediaPath(t *testing.T) {
	url := "https://example.com/feed.xml"
	cfg := curation.Config{
		Sources: []curation.SourceFeed{{ID: "source", URL: url}},
		Feeds:   []curation.LogicalFeed{{ID: "feed-01", Source: "source", Order: curation.NewestFirst}},
	}
	current := catalog.Catalog{Feeds: []catalog.Feed{{ID: 7, URL: url}}}
	logicalIDs, err := cfg.LogicalFeedIDs(current)
	if err != nil {
		t.Fatalf("LogicalFeedIDs() returned error: %v", err)
	}
	episodeValue := catalog.Episode{FeedID: 7, GUID: "episode-1", Title: "Episode", Enclosure: catalog.Enclosure{Type: "audio/mpeg"}}
	relative := (Resolver(logicalIDs)).RelativePathFor(episodeValue)
	if _, err := devicefs.BuildFilePlan(nil, []devicefs.FileCopy{{Relative: relative}}, nil, nil); err != nil {
		t.Fatalf("BuildFilePlan() rejected path for validated logical ID %q (%q): %v", cfg.Feeds[0].ID, relative, err)
	}
}

func TestResolverWithManagedPathsUsesActualDeviceExtension(t *testing.T) {
	episodeValue := catalog.Episode{FeedID: 7, GUID: "episode-1", Title: "Episode", Enclosure: catalog.Enclosure{Type: "audio/mpeg"}}
	base := Resolver{7: "podcast"}
	sourcePath := base.RelativePathFor(episodeValue)
	actualPath := strings.TrimSuffix(sourcePath, ".mp3") + ".m4a"
	resolver := base.WithManagedPaths([]catalog.Episode{episodeValue}, []string{actualPath})

	if got := resolver.RelativePathFor(episodeValue); got != actualPath {
		t.Fatalf("RelativePathFor() = %q, want managed path %q", got, actualPath)
	}
	if got := resolver.SourcePathFor(episodeValue); got != sourcePath {
		t.Fatalf("SourcePathFor() = %q, want source-derived path %q", got, sourcePath)
	}
	if got, err := resolver.PathForExtension(episodeValue, ".mp3"); err != nil || got != sourcePath {
		t.Fatalf("PathForExtension() = %q, %v; want source path %q", got, err, sourcePath)
	}
}

func TestPathForExtensionRejectsUnsafeExtension(t *testing.T) {
	resolver := Resolver{1: "podcast"}
	episodeValue := catalog.Episode{FeedID: 1, GUID: "episode"}
	if _, err := resolver.PathForExtension(episodeValue, "../outside"); err == nil {
		t.Fatal("PathForExtension() accepted an unsafe extension")
	}
}
