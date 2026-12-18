package tomlconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestFormatPreservesExplicitFieldsAndOmitsUnspecifiedFields(t *testing.T) {
	input := []byte(`# human note
[[source]]
id = "news"
url = "https://example.com/news.xml"

[[source]]
id = "sports"
url = "https://example.com/sports.xml"

[[feed]]
id = "world"
source = "news"
order = "newest_first"
archive = false
limit = 3

[feed.filter]
title_contains = "World"

[[feed]]
id = "sports"
source = "sports"
order = "newest_first"

[[briefing]]
id = "morning"

[[briefing.section]]
feed = "world"
order = "oldest_first"
limit = 2

[[briefing.section]]
feed = "sports"
order = "oldest_first"
limit = 1
`)

	formatted, err := Format(input)
	if err != nil {
		t.Fatalf("Format() returned error: %v", err)
	}
	text := string(formatted)
	if strings.Contains(text, "human note") {
		t.Fatal("Format() retained comments")
	}
	for _, key := range []string{"archive = false", "limit = 3", `title_contains = "World"`} {
		if !strings.Contains(text, key) {
			t.Errorf("formatted TOML omitted explicit value %q:\n%s", key, text)
		}
	}
	for _, key := range []string{"artist =", "unplayed_only =", "description_contains =", "title_excludes =", "[trash]"} {
		if strings.Contains(text, key) {
			t.Errorf("formatted TOML added unspecified value %q:\n%s", key, text)
		}
	}
	config, err := Parse(strings.NewReader(text))
	if err != nil {
		t.Fatalf("formatted TOML is not valid device configuration: %v", err)
	}
	if config.Sources[0].ID != "news" || config.Sources[1].ID != "sports" || config.Feeds[0].ID != "world" || config.Feeds[1].ID != "sports" {
		t.Fatalf("Format() changed configuration order: sources=%+v feeds=%+v", config.Sources, config.Feeds)
	}
	if config.Briefings[0].Sections[0].Feed != "world" || config.Briefings[0].Sections[1].Feed != "sports" {
		t.Fatalf("Format() changed briefing section order: %+v", config.Briefings[0].Sections)
	}
}

func TestSaveFormattedWritesNormalizedTOML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device.toml")
	input := []byte("# comment\n[trash]\nlimit = 100\n")
	if err := SaveFormatted(path, input); err != nil {
		t.Fatalf("SaveFormatted() returned error: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "comment") || !strings.Contains(string(got), "limit = 100") {
		t.Fatalf("installed TOML = %q, want normalized TOML without comments", got)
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

func TestFormatPreservesRockboxIntegration(t *testing.T) {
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
	if err := SaveFormatted(path, []byte(input)); err != nil {
		t.Fatalf("SaveFormatted() returned error: %v", err)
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
	for _, name := range []string{"device.template.toml", "daily-briefing.toml"} {
		t.Run(name, func(t *testing.T) {
			directory := filepath.Join("..", "..", "..", "examples")
			if name == "device.template.toml" {
				directory = filepath.Join("..", "..", "..", "configs")
			}
			path := filepath.Join(directory, name)
			if _, err := Load(path); err != nil {
				t.Fatalf("Load(%q) returned error: %v", path, err)
			}
		})
	}
}

func TestDeviceTemplateDocumentsEverySupportedConfigurationKey(t *testing.T) {
	path := filepath.Join("..", "..", "..", "configs", "device.template.toml")
	config, err := Load(path)
	if err != nil {
		t.Fatalf("Load(device template) returned error: %v", err)
	}
	if len(config.Sources) != 0 || len(config.Feeds) != 0 || len(config.Briefings) != 0 || config.Trash != nil {
		t.Fatalf("unmodified template activates configuration: %+v", config)
	}
	defaults, err := Parse(strings.NewReader("" +
		"[[source]]\nid = \"source\"\nurl = \"https://example.com/feed.xml\"\n" +
		"[[feed]]\nid = \"feed\"\nsource = \"source\"\norder = \"newest_first\"\n"))
	if err != nil {
		t.Fatalf("Parse(minimal device config) returned error: %v", err)
	}
	if defaults.Feeds[0].Archive || defaults.Feeds[0].Limit != 0 || defaults.Feeds[0].UnplayedOnly || defaults.Feeds[0].Artist != "" || !reflect.DeepEqual(defaults.Feeds[0].Filter, curation.Filter{}) || defaults.Trash != nil || defaults.Integrations.Rockbox.TagCacheUpdateMarker {
		t.Fatalf("omitted device settings do not match documented defaults: %+v", defaults)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(contents)
	for _, key := range []string{
		"id =", "url =", "title =", "source =", "artist =", "archive =", "order =", "limit =", "unplayed_only =",
		"title_contains =", "description_contains =", "title_excludes =", "feed =", "tagcache_update_marker =",
	} {
		if !strings.Contains(text, key) {
			t.Errorf("device template does not document %q", key)
		}
	}
	for _, removed := range []string{"title_exclude =", "verify_media", "staging"} {
		if strings.Contains(text, removed) {
			t.Errorf("device template contains removed key %q", removed)
		}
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

func TestParseRejectsOverlongGeneratedPlaylistBeforeDeviceUse(t *testing.T) {
	input := "[[source]]\nid = \"source\"\nurl = \"https://example.com/feed.xml\"\n\n" +
		"[[feed]]\nid = \"feed\"\nsource = \"source\"\norder = \"newest_first\"\ntitle = \"" + strings.Repeat("a", 251) + "\"\n"
	if _, err := Parse(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "playlist filename") {
		t.Fatalf("Parse() error = %v, want overlong generated playlist filename rejection", err)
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
