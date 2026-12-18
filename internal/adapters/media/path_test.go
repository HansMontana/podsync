package media

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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

func TestGeneratedMediaFilenameIsBoundedByBytesAndKeepsSuffix(t *testing.T) {
	episodeValue := catalog.Episode{
		FeedID:      7,
		GUID:        "long-title",
		Title:       strings.Repeat("界", 120),
		PublishedAt: time.Date(2026, 9, 20, 23, 0, 0, 0, time.UTC),
		Enclosure:   catalog.Enclosure{Type: "audio/mpeg"},
	}
	resolver := Resolver{7: "podcast"}
	for _, extension := range []string{".mp3", ".audio", ".1234567"} {
		t.Run(extension, func(t *testing.T) {
			relative := resolver.RelativePathFor(episodeValue)
			if extension != ".mp3" {
				var err error
				relative, err = resolver.PathForExtension(episodeValue, extension)
				if err != nil {
					t.Fatal(err)
				}
			}
			name := relative[strings.LastIndex(relative, "/")+1:]
			if len(name) > 255 || !utf8.ValidString(name) {
				t.Fatalf("media filename has %d bytes or invalid UTF-8: %q", len(name), name)
			}
			suffix := " - 2026-09-20 -- " + IdentityHash(episodeValue) + extension
			if !strings.HasSuffix(name, suffix) {
				t.Fatalf("filename %q lost date, identity hash, or actual extension suffix %q", name, suffix)
			}
			title := strings.TrimSuffix(name, suffix)
			if title == "" || !strings.HasPrefix(sanitizeTitle(episodeValue.Title), title) {
				t.Fatalf("truncated title %q is not a non-empty prefix of the sanitized title", title)
			}
			remaining := 255 - len(suffix)
			var expectedTitle strings.Builder
			for _, character := range sanitizeTitle(episodeValue.Title) {
				if expectedTitle.Len()+utf8.RuneLen(character) > remaining {
					break
				}
				expectedTitle.WriteRune(character)
			}
			if title != expectedTitle.String() {
				t.Fatalf("truncated title = %q, want longest UTF-8-safe prefix %q", title, expectedTitle.String())
			}
		})
	}
}

func TestShortMediaFilenameRemainsByteForByteStable(t *testing.T) {
	episodeValue := catalog.Episode{FeedID: 1, GUID: "ordinary", Title: "Ordinary episode", Enclosure: catalog.Enclosure{Type: "audio/ogg"}}
	want := "Podcasts/feed-1/Ordinary episode - unknown-date -- " + IdentityHash(episodeValue) + ".ogg"
	if got := (Resolver{1: "feed-1"}).RelativePathFor(episodeValue); got != want {
		t.Fatalf("RelativePathFor() = %q, want unchanged ordinary path %q", got, want)
	}
}

func TestManagedLegacyLongSourcePathRemainsExactUnsignedReuseCandidate(t *testing.T) {
	episodeValue := catalog.Episode{
		FeedID:    1,
		GUID:      "legacy-long-title",
		Title:     strings.Repeat("界", 120),
		Enclosure: catalog.Enclosure{Type: "audio/mpeg"},
	}
	base := Resolver{1: "feed-1"}
	legacyPath := "Podcasts/feed-1/" + sanitizeTitle(episodeValue.Title) + " - unknown-date -- " + IdentityHash(episodeValue) + ".mp3"
	if len(legacyPath[strings.LastIndex(legacyPath, "/")+1:]) <= 255 {
		t.Fatal("fixture does not represent a legacy overlong component")
	}
	resolver := base.WithManagedPaths([]catalog.Episode{episodeValue}, []string{legacyPath})
	if got := resolver.RelativePathFor(episodeValue); got != legacyPath {
		t.Fatalf("managed path = %q, want exact committed legacy path %q", got, legacyPath)
	}
	if got := resolver.SourcePathFor(episodeValue); got != legacyPath {
		t.Fatalf("source path = %q, want exact committed legacy source path %q", got, legacyPath)
	}

	changed := episodeValue
	changed.Title = "Corrected metadata"
	changedResolver := base.WithManagedPaths([]catalog.Episode{changed}, []string{legacyPath})
	if got := changedResolver.RelativePathFor(changed); got != legacyPath {
		t.Fatalf("managed path after metadata correction = %q, want committed path %q", got, legacyPath)
	}
	if got := changedResolver.SourcePathFor(changed); got == legacyPath {
		t.Fatalf("changed metadata broadened unsigned reuse of %q", legacyPath)
	}
}

func TestValidatedLogicalFeedIDProducesManagedMediaPath(t *testing.T) {
	url := "https://example.com/feed.xml"
	cfg := curation.Config{
		Sources: []curation.SourceFeed{{ID: "source", URL: url}},
		Feeds:   []curation.LogicalFeed{{ID: "feed-1", Source: "source", Order: curation.NewestFirst}},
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
