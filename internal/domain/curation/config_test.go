package curation

import (
	"strings"
	"testing"
)

func TestValidateRejectsPlaylistFilenameCollision(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds: []LogicalFeed{
			{ID: "morning", Title: "Daily News", Source: "news", Order: NewestFirst},
			{ID: "evening", Title: "Daily/News", Source: "news", Order: NewestFirst},
		},
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "playlist filename") {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestValidateAllowsNumberedLogicalFeedIDs(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "source", URL: "https://example.com/feed.xml"}},
		Feeds: []LogicalFeed{
			{ID: "primary", Source: "source", Order: NewestFirst},
			{ID: "feed-1", Source: "source", Order: NewestFirst},
			{ID: "feed-10", Source: "source", Order: NewestFirst},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() rejected numbered logical feed ID: %v", err)
	}
}

func TestValidateBoundsLogicalFeedDirectoryComponent(t *testing.T) {
	validID := strings.Repeat("a", 255)
	valid := Config{
		Sources: []SourceFeed{{ID: "source", URL: "https://example.com/feed.xml"}},
		Feeds:   []LogicalFeed{{ID: validID, Title: "Short playlist", Source: "source", Order: NewestFirst}},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("Validate() rejected a 255-byte logical feed ID: %v", err)
	}

	invalid := valid
	invalid.Feeds = append([]LogicalFeed(nil), valid.Feeds...)
	invalid.Feeds[0].ID += "a"
	if err := invalid.Validate(); err == nil || !strings.Contains(err.Error(), "logical feed ID") || !strings.Contains(err.Error(), "255") {
		t.Fatalf("Validate() error for 256-byte logical feed ID = %v, want actionable component-length error", err)
	}
}

func TestValidateBoundsGeneratedPlaylistComponentIncludingExtension(t *testing.T) {
	configurations := []struct {
		name string
		make func(string) Config
	}{
		{
			name: "logical feed",
			make: func(title string) Config {
				return Config{
					Sources: []SourceFeed{{ID: "source", URL: "https://example.com/feed.xml"}},
					Feeds:   []LogicalFeed{{ID: "feed", Title: title, Source: "source", Order: NewestFirst}},
				}
			},
		},
		{
			name: "briefing",
			make: func(title string) Config {
				return Config{
					Sources:   []SourceFeed{{ID: "source", URL: "https://example.com/feed.xml"}},
					Feeds:     []LogicalFeed{{ID: "feed", Title: "Feed", Source: "source", Order: NewestFirst}},
					Briefings: []Briefing{{ID: "briefing", Title: title, Sections: []BriefingSection{{Feed: "feed", Order: NewestFirst, Limit: 1}}}},
				}
			},
		},
		{
			name: "trash",
			make: func(title string) Config {
				return Config{Trash: &TrashConfig{Title: title, Limit: 1}}
			},
		},
	}
	for _, configured := range configurations {
		t.Run(configured.name, func(t *testing.T) {
			if err := configured.make(strings.Repeat("a", 250)).Validate(); err != nil {
				t.Fatalf("Validate() rejected 255-byte playlist component: %v", err)
			}
			if err := configured.make(strings.Repeat("a", 251)).Validate(); err == nil || !strings.Contains(err.Error(), "playlist filename") || !strings.Contains(err.Error(), "255") {
				t.Fatalf("Validate() error for 256-byte playlist component = %v, want actionable length error", err)
			}
			if err := configured.make(strings.Repeat("é", 126)).Validate(); err == nil || !strings.Contains(err.Error(), "playlist filename") {
				t.Fatalf("Validate() accepted overlong multibyte playlist component")
			}
		})
	}
}

func TestPlaylistFilenamePreservesFilesystemSafeCharacters(t *testing.T) {
	tests := []struct {
		title    string
		fallback string
		want     string
	}{
		{title: "# DAILY BRIEFING", fallback: "daily", want: "# DAILY BRIEFING"},
		{title: "× TRASH", fallback: "trash", want: "× TRASH"},
		{title: "Ask a Spaceman!", fallback: "spaceman", want: "Ask a Spaceman!"},
		{title: "The World, the Universe + Us", fallback: "world", want: "The World, the Universe + Us"},
		{title: "Süddeutsche Zeitung", fallback: "sz", want: "Süddeutsche Zeitung"},
		{title: "e\u0301", fallback: "accent", want: "e\u0301"},
		{title: ".hidden", fallback: "hidden", want: "hidden"},
		{title: "...", fallback: "fallback", want: "fallback"},
	}
	for _, test := range tests {
		t.Run(test.title, func(t *testing.T) {
			if got := PlaylistFilename(test.title, test.fallback); got != test.want {
				t.Fatalf("PlaylistFilename(%q, %q) = %q, want %q", test.title, test.fallback, got, test.want)
			}
		})
	}
}

func TestPlaylistFilenameReplacesFilesystemUnsafeCharacters(t *testing.T) {
	for _, character := range []rune{'<', '>', ':', '"', '/', '\\', '|', '?', '*', '\x00', '\x1f'} {
		t.Run(string(character), func(t *testing.T) {
			if got := PlaylistFilename("A"+string(character)+"B", "fallback"); got != "A B" {
				t.Fatalf("PlaylistFilename() = %q, want %q", got, "A B")
			}
		})
	}
}

func TestValidateAllowsDistinctPlaylistTitlesWithLegalPrefix(t *testing.T) {
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds: []LogicalFeed{
			{ID: "daily", Title: "Daily Briefing", Source: "news", Order: NewestFirst},
			{ID: "featured", Title: "# Daily Briefing", Source: "news", Order: NewestFirst},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() rejected distinct playlist titles: %v", err)
	}
}

func TestTrashConfigRequiresPositiveLimit(t *testing.T) {
	for _, limit := range []int{0, -1} {
		cfg := Config{Trash: &TrashConfig{Limit: limit}}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "trash limit") {
			t.Fatalf("Validate() with trash limit %d returned %v", limit, err)
		}
	}
}

func TestTrashPlaylistTitleDefaultsAndCollidesAfterSanitization(t *testing.T) {
	if got := (TrashConfig{}).EffectiveTitle(); got != DefaultTrashPlaylistTitle {
		t.Fatalf("EffectiveTitle() = %q, want %q", got, DefaultTrashPlaylistTitle)
	}
	cfg := Config{
		Sources: []SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []LogicalFeed{{ID: "news", Title: "Daily News", Source: "news", Order: NewestFirst}},
		Trash:   &TrashConfig{Title: "Daily/News", Limit: 100},
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "playlist filename") {
		t.Fatalf("Validate() returned %v for colliding Trash title", err)
	}
}
