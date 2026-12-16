package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/playlists"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
	"github.com/HansMontana/podsync/internal/domain/playback"
)

func TestBriefingFallbackUsesBroaderOrderedEligibleCandidates(t *testing.T) {
	cfg := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Source: "news", Order: curation.NewestFirst}},
	}
	newest := catalog.Episode{FeedID: 1, GUID: "newest", Title: "Consumed newest", PublishedAt: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)}
	selected := catalog.Episode{FeedID: 1, GUID: "selected", Title: "Unavailable selected", PublishedAt: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)}
	older := catalog.Episode{FeedID: 1, GUID: "older", Title: "Previously listed older", PublishedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)}
	section := curation.BriefingSection{Feed: "news", Order: curation.NewestFirst, Limit: 2, UnplayedOnly: true}
	briefing := curation.Briefing{ID: "daily", Sections: []curation.BriefingSection{section}}
	states := map[string]playback.State{newest.IdentityKey(): {Known: true, Skipped: true}}
	current := catalog.Catalog{
		Feeds:    []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}},
		Episodes: []catalog.Episode{older, selected, newest},
	}
	resolver := media.Resolver{1: "news"}
	olderPath := resolver.RelativePathFor(older)
	newestPath := resolver.RelativePathFor(newest)
	root := t.TempDir()
	fullOlderPath := filepath.Join(root, filepath.FromSlash(olderPath))
	if err := os.MkdirAll(filepath.Dir(fullOlderPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullOlderPath, []byte("previously playable media"), 0o644); err != nil {
		t.Fatal(err)
	}
	previous := map[string]struct{}{olderPath: {}, newestPath: {}}
	managed := map[string]struct{}{olderPath: {}, newestPath: {}}
	plan, err := makeBriefingPlaylistFallbackPlan(cfg, current, briefing, states, "Playlists/Daily.m3u8", previous, resolver, managed)
	if err != nil {
		t.Fatalf("makeBriefingPlaylistFallbackPlan() returned error: %v", err)
	}
	if len(plan.groups) != 1 || len(plan.groups[0].selected) != 1 || plan.groups[0].selected[0].GUID != selected.GUID {
		t.Fatalf("selected recovery window = %+v, want only the unconsumed item inside the two-episode window", plan.groups)
	}
	if len(plan.groups[0].ordered) != 2 || plan.groups[0].ordered[0].GUID != selected.GUID || plan.groups[0].ordered[1].GUID != older.GUID {
		t.Fatalf("ordered eligible recovery candidates = %+v, want selected then previously listed older candidate", plan.groups[0].ordered)
	}
	initial := []applicationdevice.PlaylistFile{{
		Relative: "Playlists/Daily.m3u8",
		Content:  playlists.M3U([]playlists.Track{{Episode: selected, Path: filepath.ToSlash(filepath.Join("..", filepath.FromSlash(resolver.RelativePathFor(selected))))}}),
	}}
	updated, paths, err := addPreviouslyListedFallbacks(root, devicefs.New(), resolver, nil, []playlistFallbackPlan{plan}, map[string]catalog.Episode{selected.IdentityKey(): selected}, initial)
	if err != nil {
		t.Fatalf("addPreviouslyListedFallbacks() returned error: %v", err)
	}
	if len(paths) != 1 || paths[0] != olderPath {
		t.Fatalf("retained fallback paths = %v, want only %q", paths, olderPath)
	}
	content := string(updated[0].Content)
	if !strings.Contains(content, "Previously listed older") || strings.Contains(content, "Consumed newest") || strings.Contains(content, "Unavailable selected") {
		t.Fatalf("fallback playlist = %q, want only the ordered previously listed eligible candidate", content)
	}
}
