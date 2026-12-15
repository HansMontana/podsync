package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestMain(m *testing.M) {
	cacheDirectory, err := os.MkdirTemp("", "podsync-test-cache-")
	if err != nil {
		os.Exit(1)
	}
	previousHome, hadHome := os.LookupEnv("HOME")
	previousCacheDirectory, hadCacheDirectory := os.LookupEnv("XDG_CACHE_HOME")
	previousConfigDirectory, hadConfigDirectory := os.LookupEnv("XDG_CONFIG_HOME")
	restoreEnvironment := func() {
		if hadConfigDirectory {
			_ = os.Setenv("XDG_CONFIG_HOME", previousConfigDirectory)
		} else {
			_ = os.Unsetenv("XDG_CONFIG_HOME")
		}
		if hadCacheDirectory {
			_ = os.Setenv("XDG_CACHE_HOME", previousCacheDirectory)
		} else {
			_ = os.Unsetenv("XDG_CACHE_HOME")
		}
		if hadHome {
			_ = os.Setenv("HOME", previousHome)
		} else {
			_ = os.Unsetenv("HOME")
		}
	}
	if err := os.Setenv("HOME", cacheDirectory); err != nil {
		restoreEnvironment()
		_ = os.RemoveAll(cacheDirectory)
		os.Exit(1)
	}
	if err := os.Setenv("XDG_CACHE_HOME", cacheDirectory); err != nil {
		restoreEnvironment()
		_ = os.RemoveAll(cacheDirectory)
		os.Exit(1)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", filepath.Join(cacheDirectory, "config")); err != nil {
		restoreEnvironment()
		_ = os.RemoveAll(cacheDirectory)
		os.Exit(1)
	}
	exitCode := m.Run()
	restoreEnvironment()
	_ = os.RemoveAll(cacheDirectory)
	os.Exit(exitCode)
}

func writeDeviceConfigFixture(t *testing.T, path string, config curation.Config) {
	t.Helper()
	document := make(map[string]any)
	if len(config.Sources) > 0 {
		sources := make([]map[string]any, len(config.Sources))
		for i, source := range config.Sources {
			sources[i] = map[string]any{"id": source.ID, "url": source.URL}
		}
		document["source"] = sources
	}
	if len(config.Feeds) > 0 {
		feeds := make([]map[string]any, len(config.Feeds))
		for i, feed := range config.Feeds {
			filter := map[string]any{
				"title_contains":       feed.Filter.TitleContains,
				"description_contains": feed.Filter.DescriptionContains,
			}
			if len(feed.Filter.TitleExcludes) > 0 {
				filter["title_excludes"] = feed.Filter.TitleExcludes
			}
			feeds[i] = map[string]any{
				"id":            feed.ID,
				"title":         feed.Title,
				"artist":        feed.Artist,
				"source":        feed.Source,
				"archive":       feed.Archive,
				"order":         string(feed.Order),
				"limit":         feed.Limit,
				"unplayed_only": feed.UnplayedOnly,
				"filter":        filter,
			}
		}
		document["feed"] = feeds
	}
	if len(config.Briefings) > 0 {
		briefings := make([]map[string]any, len(config.Briefings))
		for i, briefing := range config.Briefings {
			sections := make([]map[string]any, len(briefing.Sections))
			for j, section := range briefing.Sections {
				sections[j] = map[string]any{
					"feed":          section.Feed,
					"order":         string(section.Order),
					"limit":         section.Limit,
					"unplayed_only": section.UnplayedOnly,
				}
			}
			briefings[i] = map[string]any{"id": briefing.ID, "title": briefing.Title, "section": sections}
		}
		document["briefing"] = briefings
	}
	if config.Trash != nil {
		document["trash"] = map[string]any{"title": config.Trash.Title, "limit": config.Trash.Limit}
	}
	if config.Integrations.Rockbox.TagCacheUpdateMarker {
		document["integrations"] = map[string]any{
			"rockbox": map[string]any{"tagcache_update_marker": true},
		}
	}
	var contents bytes.Buffer
	if err := toml.NewEncoder(&contents).Encode(document); err != nil {
		t.Fatalf("encode device config fixture: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create device config fixture directory: %v", err)
	}
	if err := os.WriteFile(path, contents.Bytes(), 0o644); err != nil {
		t.Fatalf("write device config fixture: %v", err)
	}
}
