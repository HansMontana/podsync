package curation

import (
	"fmt"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/playback"
)

func TestFeedSelectsNewestUnplayedEpisodesAndFilters(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []LogicalFeed{{ID: "world", Source: "news", Order: NewestFirst, Filter: Filter{TitleContains: "World"}}},
	}
	newest := catalog.Episode{FeedID: 1, GUID: "new", Title: "World latest", PublishedAt: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)}
	oldest := catalog.Episode{FeedID: 1, GUID: "old", Title: "World earlier", PublishedAt: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)}
	other := catalog.Episode{FeedID: 1, GUID: "other", Title: "Sports latest", PublishedAt: time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)}

	got, err := Feed(cfg, catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}}, Episodes: []catalog.Episode{oldest, newest, other}}, "world", map[string]playback.State{
		newest.IdentityKey(): {Known: true, PlayCount: 1},
	}, true)
	if err != nil {
		t.Fatalf("Feed() returned error: %v", err)
	}
	if len(got) != 1 || got[0].GUID != "old" {
		t.Fatalf("got episodes %+v", got)
	}
}

func TestFeedTreatsUnknownPlaybackAsUnplayed(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []LogicalFeed{{ID: "news", Source: "news", Order: OldestFirst}},
	}
	episodeValue := catalog.Episode{FeedID: 1, GUID: "episode-1", PublishedAt: time.Now()}
	got, err := Feed(cfg, catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}}, Episodes: []catalog.Episode{episodeValue}}, "news", nil, true)
	if err != nil {
		t.Fatalf("Feed() returned error: %v", err)
	}
	if len(got) != 1 {
		t.Fatal("unknown playback state was incorrectly treated as played")
	}
}

func TestRegularFeedSelectionDoesNotFilterSkippedEpisodes(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []LogicalFeed{{ID: "news", Source: "news", Order: NewestFirst, UnplayedOnly: true}},
	}
	episodeValue := catalog.Episode{FeedID: 1, GUID: "episode-1", PublishedAt: time.Now()}
	got, err := Feed(cfg, catalog.Catalog{
		Feeds:    []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}},
		Episodes: []catalog.Episode{episodeValue},
	}, "news", map[string]playback.State{episodeValue.IdentityKey(): {Known: true, Skipped: true}}, false)
	if err != nil {
		t.Fatalf("Feed() returned error: %v", err)
	}
	if len(got) != 1 || got[0].GUID != episodeValue.GUID {
		t.Fatalf("got episodes %+v", got)
	}
}

func TestRegularFeedSelectionPrefersPartialLogOverTagCacheCount(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []LogicalFeed{{ID: "news", Source: "news", Order: NewestFirst, UnplayedOnly: true}},
	}
	episode := catalog.Episode{FeedID: 1, GUID: "partial", PublishedAt: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)}
	state := playback.State{Known: true, PlayCount: 3, LogKnown: true, Skipped: true}
	got, err := Feed(cfg, catalog.Catalog{
		Feeds:    []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}},
		Episodes: []catalog.Episode{episode},
	}, "news", map[string]playback.State{episode.IdentityKey(): state}, false)
	if err != nil {
		t.Fatalf("Feed() returned error: %v", err)
	}
	if len(got) != 1 || got[0].IdentityKey() != episode.IdentityKey() {
		t.Fatalf("partial episode with a TagCache count was filtered: %+v", got)
	}
}

func TestRegularFeedIncludesPartiallyListenedEpisode(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []LogicalFeed{{ID: "news", Source: "news", Order: NewestFirst, UnplayedOnly: true}},
	}
	episode := catalog.Episode{FeedID: 1, GUID: "partial", PublishedAt: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)}
	state := playback.State{Known: true, LogKnown: true, Skipped: true}
	if state.Played() || !state.Consumed() {
		t.Fatalf("partial playback Played/Consumed = %t/%t, want false/true", state.Played(), state.Consumed())
	}
	got, err := Feed(cfg, catalog.Catalog{
		Feeds:    []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}},
		Episodes: []catalog.Episode{episode},
	}, "news", map[string]playback.State{episode.IdentityKey(): state}, false)
	if err != nil {
		t.Fatalf("Feed() returned error: %v", err)
	}
	if len(got) != 1 || got[0].IdentityKey() != episode.IdentityKey() {
		t.Fatalf("regular feed excluded partially listened episode: %+v", got)
	}
}

func TestFeedSupportsOldestFirst(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []LogicalFeed{{ID: "news", Source: "news", Order: OldestFirst}},
	}
	earlier := catalog.Episode{FeedID: 1, GUID: "earlier", PublishedAt: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)}
	later := catalog.Episode{FeedID: 1, GUID: "later", PublishedAt: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)}
	got, err := Feed(cfg, catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}}, Episodes: []catalog.Episode{later, earlier}}, "news", nil, false)
	if err != nil {
		t.Fatalf("Feed() returned error: %v", err)
	}
	if len(got) != 2 || got[0].GUID != "earlier" {
		t.Fatalf("got episodes %+v", got)
	}
}

func TestFeedForSyncSelectsNewestEpisodesRegardlessOfPlaylistOrder(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []LogicalFeed{{ID: "news", Source: "news", Order: OldestFirst, Limit: 2}},
	}
	episodes := []catalog.Episode{
		{FeedID: 1, GUID: "oldest", PublishedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)},
		{FeedID: 1, GUID: "middle", PublishedAt: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)},
		{FeedID: 1, GUID: "newest", PublishedAt: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)},
	}
	got, err := FeedForSync(cfg, catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}}, Episodes: episodes}, "news", nil, false)
	if err != nil {
		t.Fatalf("FeedForSync() returned error: %v", err)
	}
	if len(got) != 2 || got[0].GUID != "newest" || got[1].GUID != "middle" {
		t.Fatalf("got episodes %+v", got)
	}
}

func TestArchiveFeedIgnoresLimitAndPlaybackFilters(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "archive", URL: "https://example.com/archive.xml"}},
		Feeds:   []LogicalFeed{{ID: "archive", Source: "archive", Archive: true, Limit: 1, UnplayedOnly: true}},
	}
	episodes := []catalog.Episode{
		{FeedID: 1, GUID: "old", PublishedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)},
		{FeedID: 1, GUID: "new", PublishedAt: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)},
	}
	got, err := FeedForSync(cfg, catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: "https://example.com/archive.xml"}}, Episodes: episodes}, "archive", map[string]playback.State{
		"guid:1:new": {Known: true, PlayCount: 1},
	}, false)
	if err != nil {
		t.Fatalf("FeedForSync() returned error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d episodes, want 2", len(got))
	}
}

func TestFeedUnplayedLimitBackfillsOlderEpisodes(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []LogicalFeed{{ID: "news", Source: "news", Order: NewestFirst, Limit: 5, UnplayedOnly: true}},
	}
	episodes := make([]catalog.Episode, 0, 6)
	playbackStates := make(map[string]playback.State)
	for i := 0; i < 6; i++ {
		current := catalog.Episode{FeedID: 1, GUID: fmt.Sprintf("episode-%d", i), PublishedAt: time.Date(2026, 9, i+1, 0, 0, 0, 0, time.UTC)}
		episodes = append(episodes, current)
		if i == 5 {
			playbackStates[current.IdentityKey()] = playback.State{Known: true, PlayCount: 1}
		}
	}
	got, err := Feed(cfg, catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}}, Episodes: episodes}, "news", playbackStates, false)
	if err != nil {
		t.Fatalf("Feed() returned error: %v", err)
	}
	if len(got) != 5 || got[0].GUID != "episode-4" || got[4].GUID != "episode-0" {
		t.Fatalf("got episodes %+v", got)
	}
}
