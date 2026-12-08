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
