package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestUpdateKeepsPriorPlayablePlaylistEntriesAfterTemporaryFailure(t *testing.T) {
	includeNewest := false
	failNewest := false
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed.xml" {
			_, _ = fmt.Fprintf(w, `<rss><channel><title>News</title>%s<item><title>Older one</title><guid>old-one</guid><pubDate>Fri, 02 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/media/old-one" type="audio/ogg"/></item><item><title>Older two</title><guid>old-two</guid><pubDate>Thu, 01 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/media/old-two" type="audio/ogg"/></item></channel></rss>`, func() string {
				if includeNewest {
					return fmt.Sprintf(`<item><title>Newest</title><guid>newest</guid><pubDate>Sat, 03 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/media/newest" type="audio/ogg"/></item>`, server.URL)
				}
				return ""
			}(), server.URL, server.URL)
			return
		}
		if r.URL.Path == "/media/newest" && failNewest {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device-config.toml")
	cfg := curation.Config{
		Sources:   []curation.SourceFeed{{ID: "news", URL: server.URL + "/feed.xml"}},
		Feeds:     []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst, Limit: 2}},
		Briefings: []curation.Briefing{{ID: "daily", Title: "Daily", Sections: []curation.BriefingSection{{Feed: "news", Order: curation.NewestFirst, Limit: 2}}}},
		Trash:     &curation.TrashConfig{Limit: 2},
	}
	writeDeviceConfigFixture(t, configPath, cfg)
	installDeviceConfigForTest(t, root, configPath)
	update := func() error { return runWithHTTPClient([]string{"update", "-device-root", root}, server.Client()) }
	if err := update(); err != nil {
		t.Fatalf("initial update failed: %v", err)
	}

	includeNewest, failNewest = true, true
	err := update()
	if err == nil || commandExitCode(err) != 2 || !strings.Contains(err.Error(), "selected episodes could not be prepared") {
		t.Fatalf("partial update error = %v, want episode-local partial completion", err)
	}
	resolver := media.Resolver{1: "news"}
	oldOne := resolver.RelativePathFor(catalog.Episode{FeedID: 1, GUID: "old-one", Title: "Older one", PublishedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Enclosure: catalog.Enclosure{URL: server.URL + "/media/old-one", Type: "audio/ogg"}})
	oldTwo := resolver.RelativePathFor(catalog.Episode{FeedID: 1, GUID: "old-two", Title: "Older two", PublishedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Enclosure: catalog.Enclosure{URL: server.URL + "/media/old-two", Type: "audio/ogg"}})
	newest := resolver.RelativePathFor(catalog.Episode{FeedID: 1, GUID: "newest", Title: "Newest", PublishedAt: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC), Enclosure: catalog.Enclosure{URL: server.URL + "/media/newest", Type: "audio/ogg"}})
	for _, name := range []string{"News.m3u8", "Daily.m3u8"} {
		playlist, readErr := os.ReadFile(filepath.Join(root, "Playlists", name))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !strings.Contains(string(playlist), oldOne) || !strings.Contains(string(playlist), oldTwo) || strings.Contains(string(playlist), newest) {
			t.Errorf("partial playlist %s = %q; want prior playable entries and no unavailable episode", name, playlist)
		}
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(oldTwo))); err != nil {
		t.Fatalf("previously playable fallback was removed: %v", err)
	}
	manifest, err := os.ReadFile(filepath.Join(root, "Podsync", "managed-files.txt"))
	if err != nil || !strings.Contains(string(manifest), oldTwo) || strings.Contains(string(manifest), newest) {
		t.Fatalf("manifest after partial update = %q, error %v", manifest, err)
	}
	trashPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "Trash.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(trashPlaylist), oldTwo) {
		t.Fatalf("fallback episode remains in Trash playlist: %q", trashPlaylist)
	}
	layout := devicefs.Layout{Root: root}
	trashState, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range trashState.Entries {
		if entry.Relative == oldTwo {
			t.Fatalf("fallback episode remains in committed Trash state: %+v", trashState)
		}
	}

	failNewest = false
	if err := update(); err != nil {
		t.Fatalf("subsequent update did not recover unavailable episode: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(newest))); err != nil {
		t.Fatalf("previously unavailable episode was not retried: %v", err)
	}
}
