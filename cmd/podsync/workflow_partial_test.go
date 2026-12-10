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
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestUpdateUsesPersistedCatalogWhenAllFeedsFail(t *testing.T) {
	feedAvailable := true
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed.xml" {
			if !feedAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, `<rss><channel><title>News</title><item><title>Episode</title><guid>episode</guid><enclosure url="%s/episode.mp3" type="audio/mpeg" length="5"/></item></channel></rss>`, server.URL)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()
	run := func(args []string) error { return runWithHTTPClient(args, server.Client()) }

	root := t.TempDir()
	hostConfig := filepath.Join(t.TempDir(), "config.toml")
	cfg := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: server.URL + "/feed.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst}},
	}
	if err := tomlconfig.Save(hostConfig, cfg); err != nil {
		t.Fatal(err)
	}
	installDeviceConfigForTest(t, root, hostConfig)
	if err := run([]string{"update", "-device-root", root}); err != nil {
		t.Fatalf("initial update failed: %v", err)
	}
	feedAvailable = false
	err := run([]string{"update", "-device-root", root})
	if err == nil || commandExitCode(err) != 2 || !strings.Contains(err.Error(), "refresh feed") {
		t.Fatalf("offline update error = %v, want partial completion for feed failure", err)
	}
	files, err := filepath.Glob(filepath.Join(root, "Podcasts", "news", "*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("offline update did not preserve device media: %v, error %v", files, err)
	}
	playlists, err := filepath.Glob(filepath.Join(root, "Playlists", "*.m3u8"))
	if err != nil || len(playlists) != 1 {
		t.Fatalf("offline update playlist paths = %v, error %v", playlists, err)
	}
	playlist, err := os.ReadFile(playlists[0])
	if err != nil || !strings.Contains(string(playlist), filepath.Base(files[0])) {
		t.Fatalf("offline update did not retain the playable playlist entry: %q, error %v", playlist, err)
	}
}

func TestUpdateUsesHostCacheWhenFeedAndDeviceMediaAreUnavailable(t *testing.T) {
	feedAvailable := true
	var mediaRequests int
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed.xml" {
			if !feedAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, `<rss><channel><title>News</title><item><title>Episode</title><guid>episode</guid><enclosure url="%s/episode.ogg" type="audio/ogg" length="5"/></item></channel></rss>`, server.URL)
			return
		}
		mediaRequests++
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device-config.toml")
	cfg := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: server.URL + "/feed.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst}},
	}
	if err := tomlconfig.Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	installDeviceConfigForTest(t, root, configPath)
	settings := hostconfig.Default()
	run := func() error {
		return runWithSettings([]string{"update", "-device-root", root}, server.Client(), settings)
	}
	if err := run(); err != nil {
		t.Fatalf("initial update failed: %v", err)
	}
	if mediaRequests != 1 {
		t.Fatalf("initial network media requests = %d, want 1", mediaRequests)
	}
	deviceFiles, err := filepath.Glob(filepath.Join(root, "Podcasts", "news", "*"))
	if err != nil || len(deviceFiles) != 1 {
		t.Fatalf("initial device episode paths = %v, error %v", deviceFiles, err)
	}
	if err := os.Remove(deviceFiles[0]); err != nil {
		t.Fatal(err)
	}
	feedAvailable = false
	err = run()
	if err == nil || commandExitCode(err) != 2 {
		t.Fatalf("offline cached update error = %v, want partial feed failure", err)
	}
	if mediaRequests != 1 {
		t.Fatalf("offline update made %d network media requests, want a cache-only recovery", mediaRequests-1)
	}
	if _, err := os.Stat(deviceFiles[0]); err != nil {
		t.Fatalf("cached episode was not restored to the device: %v", err)
	}
}

func TestUpdatePreservesDeviceFilesWhenFailedFeedsHaveNoPersistedEpisodes(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device-config.toml")
	cfg := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: server.URL + "/feed.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst}},
	}
	if err := tomlconfig.Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	installDeviceConfigForTest(t, root, configPath)
	mediaPath := "Podcasts/news/legacy.ogg"
	playlistPath := "Playlists/News.m3u8"
	mediaFile := filepath.Join(root, filepath.FromSlash(mediaPath))
	playlistFile := filepath.Join(root, filepath.FromSlash(playlistPath))
	if err := os.MkdirAll(filepath.Dir(mediaFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(playlistFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mediaFile, []byte("previous media"), 0o644); err != nil {
		t.Fatal(err)
	}
	playlist := []byte("#EXTM3U\n#EXTINF:0,Legacy episode\n../" + mediaPath + "\n")
	if err := os.WriteFile(playlistFile, playlist, 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(root, "Podsync", "managed-files.txt")
	if err := os.WriteFile(manifest, []byte(mediaPath+"\n"+playlistPath+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := runWithHTTPClient([]string{"update", "-device-root", root}, server.Client())
	if err == nil || commandExitCode(err) != 2 {
		t.Fatalf("update error = %v, want partial completion after feed failure", err)
	}
	if data, err := os.ReadFile(mediaFile); err != nil || string(data) != "previous media" {
		t.Fatalf("unmatched managed media was not preserved: %q, error %v", data, err)
	}
	if data, err := os.ReadFile(playlistFile); err != nil || string(data) != string(playlist) {
		t.Fatalf("prior playlist was not preserved: %q, error %v", data, err)
	}
}

func TestUpdatePreservesUnavailableFeedPlaylistWhileSyncingSuccessfulFeeds(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.xml":
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
		case "/b.xml":
			_, _ = fmt.Fprintf(w, `<rss><channel><title>Feed B</title><item><title>Available B</title><guid>b-one</guid><enclosure url="%s/b.mp3" type="audio/mpeg"/></item></channel></rss>`, server.URL)
		case "/b.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("audio"))
		}
	}))
	defer server.Close()
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device-config.toml")
	cfg := curation.Config{
		Sources: []curation.SourceFeed{{ID: "a", URL: server.URL + "/a.xml"}, {ID: "b", URL: server.URL + "/b.xml"}},
		Feeds: []curation.LogicalFeed{
			{ID: "a", Title: "Feed A", Source: "a", Order: curation.NewestFirst},
			{ID: "b", Title: "Feed B", Source: "b", Order: curation.NewestFirst},
		},
		Briefings: []curation.Briefing{{ID: "daily", Title: "Daily", Sections: []curation.BriefingSection{
			{Feed: "a", Order: curation.NewestFirst, Limit: 2},
			{Feed: "b", Order: curation.NewestFirst, Limit: 2},
		}}},
	}
	if err := tomlconfig.Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	installDeviceConfigForTest(t, root, configPath)
	legacyMedia := "Podcasts/a/legacy.ogg"
	unlistedMedia := "Podcasts/a/unlisted.ogg"
	legacyPlaylist := "Playlists/Feed A.m3u8"
	dailyPlaylist := "Playlists/Daily.m3u8"
	mediaPath := filepath.Join(root, filepath.FromSlash(legacyMedia))
	playlistPath := filepath.Join(root, filepath.FromSlash(legacyPlaylist))
	if err := os.MkdirAll(filepath.Dir(mediaPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(playlistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mediaPath, []byte("old media"), 0o644); err != nil {
		t.Fatal(err)
	}
	unlistedPath := filepath.Join(root, filepath.FromSlash(unlistedMedia))
	if err := os.WriteFile(unlistedPath, []byte("previously managed media"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyContent := []byte("#EXTM3U\n#EXTINF:0,Legacy A\n../" + legacyMedia + "\n")
	if err := os.WriteFile(playlistPath, legacyContent, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(dailyPlaylist)), legacyContent, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Podsync", "managed-files.txt"), []byte(legacyMedia+"\n"+unlistedMedia+"\n"+legacyPlaylist+"\n"+dailyPlaylist+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := runWithHTTPClient([]string{"update", "-device-root", root}, server.Client())
	if err == nil || commandExitCode(err) != 2 || !strings.Contains(err.Error(), "refresh feed") {
		t.Fatalf("update error = %v, want partial feed failure", err)
	}
	if data, err := os.ReadFile(mediaPath); err != nil || string(data) != "old media" {
		t.Fatalf("failed-feed media was not preserved: %q, error %v", data, err)
	}
	if data, err := os.ReadFile(unlistedPath); err != nil || string(data) != "previously managed media" {
		t.Fatalf("unlisted failed-feed media was not preserved: %q, error %v", data, err)
	}
	if data, err := os.ReadFile(playlistPath); err != nil || string(data) != string(legacyContent) {
		t.Fatalf("failed-feed playlist was not preserved: %q, error %v", data, err)
	}
	dailyContent, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dailyPlaylist)))
	if err != nil || !strings.Contains(string(dailyContent), "Legacy A") || !strings.Contains(string(dailyContent), "Available B") {
		t.Fatalf("briefing did not preserve the failed section and update the successful section: %q, error %v", dailyContent, err)
	}
	if files, err := filepath.Glob(filepath.Join(root, "Podcasts", "b", "*")); err != nil || len(files) != 1 {
		t.Fatalf("successful feed media was not synced: %v, error %v", files, err)
	}
	bPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "Feed B.m3u8"))
	if err != nil || !strings.Contains(string(bPlaylist), "Available B") {
		t.Fatalf("successful feed playlist was not updated: %q, error %v", bPlaylist, err)
	}
	manifest, err := os.ReadFile(filepath.Join(root, "Podsync", "managed-files.txt"))
	if err != nil || !strings.Contains(string(manifest), legacyMedia) {
		t.Fatalf("manifest lost failed-feed media: %q, error %v", manifest, err)
	}
}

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
	if err := tomlconfig.Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	installDeviceConfigForTest(t, root, configPath)
	update := func() error { return runWithHTTPClient([]string{"update", "-device-root", root}, server.Client()) }
	if err := update(); err != nil {
		t.Fatalf("initial update failed: %v", err)
	}

	includeNewest, failNewest = true, true
	err := update()
	if err == nil || commandExitCode(err) != 2 || !strings.Contains(err.Error(), "selected episodes unavailable") {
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
