package tomlconfig

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestSaveAndLoadRoundTrip(t *testing.T) {
	path := t.TempDir() + "/Podsync/podsync.toml"
	want := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "world", Title: "World", Source: "news", Order: curation.NewestFirst}},
		Briefings: []curation.Briefing{{
			ID:       "morning",
			Title:    "# DAILY BRIEFING",
			Sections: []curation.BriefingSection{{Feed: "world", Order: curation.OldestFirst, Limit: 3, UnplayedOnly: true}},
		}},
		Trash: &curation.TrashConfig{Title: "× TRASH", Limit: 100},
	}
	if err := Save(path, want); err != nil {
		t.Fatalf("Save() returned error: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got config %+v, want %+v", got, want)
	}
}

func TestParseTrashConfigWithDefaultTitle(t *testing.T) {
	cfg, err := Parse(strings.NewReader("[trash]\nlimit = 100\n"))
	if err != nil {
		t.Fatalf("Parse() returned error: %v", err)
	}
	if cfg.Trash == nil || cfg.Trash.Limit != 100 || cfg.Trash.EffectiveTitle() != curation.DefaultTrashPlaylistTitle {
		t.Fatalf("got Trash config %+v", cfg.Trash)
	}
}

func TestParseConfig(t *testing.T) {
	input := `
[[source]]
id = "news"
url = "https://example.com/news.xml"

[[feed]]
id = "world"
title = "World News"
source = "news"
order = "newest_first"

[feed.filter]
title_contains = "World"
title_excludes = ["World War"]

[[briefing]]
id = "morning"
title = "Morning Briefing"

[[briefing.section]]
feed = "world"
order = "oldest_first"
limit = 2
unplayed_only = true
`

	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse() returned error: %v", err)
	}
	if cfg.Sources[0].ID != "news" || cfg.Feeds[0].Filter.TitleContains != "World" || len(cfg.Feeds[0].Filter.TitleExcludes) != 1 {
		t.Fatalf("got config %+v", cfg)
	}
	if cfg.Briefings[0].Sections[0].UnplayedOnly != true {
		t.Fatalf("got briefing %+v", cfg.Briefings[0])
	}
}

func TestParseAndSaveRockboxIntegration(t *testing.T) {
	input := `
[[source]]
id = "news"
url = "https://example.com/news.xml"

[integrations.rockbox]
tagcache_update_marker = true
`
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse() returned error: %v", err)
	}
	if !cfg.Integrations.Rockbox.TagCacheUpdateMarker {
		t.Fatal("Rockbox TagCache marker opt-in was not parsed")
	}

	path := filepath.Join(t.TempDir(), "podsync.toml")
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save() returned error: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if !got.Integrations.Rockbox.TagCacheUpdateMarker {
		t.Fatal("Rockbox TagCache marker opt-in was not preserved")
	}
}

func TestExampleConfigsParseAndValidate(t *testing.T) {
	for _, name := range []string{"podcasts.toml", "daily-briefing.toml"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("..", "..", "..", "examples", name)
			if _, err := Load(path); err != nil {
				t.Fatalf("Load(%q) returned error: %v", path, err)
			}
		})
	}
}

func TestEnsureSourcesAddsMissingFeedsAndPreservesExistingMetadata(t *testing.T) {
	cfg := curation.Config{Sources: []curation.SourceFeed{
		{ID: "existing", URL: "https://example.com/existing.xml"},
		{ID: "new", URL: "https://example.com/new.xml"},
	}}
	current := catalog.Catalog{Feeds: []catalog.Feed{{ID: 4, Name: "Existing name", URL: "https://EXAMPLE.com:443/existing.xml", ETag: `"etag"`}}}
	got, err := cfg.EnsureSources(current)
	if err != nil {
		t.Fatalf("EnsureSources() returned error: %v", err)
	}
	want := catalog.Catalog{Feeds: []catalog.Feed{
		{ID: 4, Name: "Existing name", URL: "https://EXAMPLE.com:443/existing.xml", ETag: `"etag"`},
		{ID: 5, Name: "new", URL: "https://example.com/new.xml"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got state %+v, want %+v", got, want)
	}
}

func TestConfigFilterMatchesCaseInsensitively(t *testing.T) {
	filter := curation.Filter{TitleContains: "world", DescriptionContains: "Politics"}
	if !filter.Matches(catalog.Episode{Title: "WORLD today", Description: "Politics and context"}) {
		t.Fatal("filter did not match episode")
	}
	if filter.Matches(catalog.Episode{Title: "Sports", Description: "Politics and context"}) {
		t.Fatal("filter matched an unrelated title")
	}
}

func TestConfigRejectsUnknownLogicalFeedSource(t *testing.T) {
	input := `
[[feed]]
id = "world"
source = "missing"
order = "newest_first"
`

	if _, err := Parse(strings.NewReader(input)); err == nil {
		t.Fatal("Parse() accepted an unknown source")
	}
}

func TestConfigRejectsInvalidBriefingLimit(t *testing.T) {
	input := `
[[source]]
id = "news"
url = "https://example.com/news.xml"

[[feed]]
id = "world"
source = "news"
order = "newest_first"

[[briefing]]
id = "morning"

[[briefing.section]]
feed = "world"
order = "newest_first"
limit = 0
`

	if _, err := Parse(strings.NewReader(input)); err == nil {
		t.Fatal("Parse() accepted a non-positive briefing limit")
	}
}

func TestConfigRejectsNegativeLogicalFeedLimit(t *testing.T) {
	input := `
[[source]]
id = "news"
url = "https://example.com/news.xml"

[[feed]]
id = "news"
source = "news"
order = "newest_first"
limit = -1
`
	if _, err := Parse(strings.NewReader(input)); err == nil {
		t.Fatal("Parse() accepted a negative logical feed limit")
	}
}

func TestParseRejectsUnknownKeysAndUnsafeIDs(t *testing.T) {
	for _, input := range []string{
		"unknown = true\n",
		"[[source]]\nid = \"../escape\"\nurl = \"https://example.com/feed\"\n",
		"[[source]]\nid = \"news\"\nurl = \"https://example.com/feed\"\n[[feed]]\nid = \"news\"\nsource = \"news\"\norder = \"newest_first\"\n[[briefing]]\nid = \"news\"\n",
	} {
		if _, err := Parse(strings.NewReader(input)); err == nil {
			t.Fatalf("Parse() accepted unsafe configuration %q", input)
		}
	}
}
