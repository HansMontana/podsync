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
