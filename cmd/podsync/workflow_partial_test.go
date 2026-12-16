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
	writeDeviceConfigFixture(t, hostConfig, cfg)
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
	writeDeviceConfigFixture(t, configPath, cfg)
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
	writeDeviceConfigFixture(t, configPath, cfg)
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
	writeDeviceConfigFixture(t, configPath, cfg)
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

func TestUpdatePreservesAmbiguousBriefingThroughMediaFailureAndRecovers(t *testing.T) {
	sharedAvailable := false
	otherAvailable := false
	failedMediaAvailable := false
	replacementRequests := 0
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/shared.xml":
			if !sharedAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, `<rss><channel><title>Shared</title><item><title>Recovered later partition</title><guid>shared-recovered</guid><enclosure url="%s/shared-recovered.mp3" type="audio/mpeg"/></item></channel></rss>`, server.URL)
		case "/other.xml":
			if !otherAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, `<rss><channel><title>Other</title><item><title>Recovered other source</title><guid>other-recovered</guid><enclosure url="%s/other-recovered.mp3" type="audio/mpeg"/></item></channel></rss>`, server.URL)
		case "/independent.xml":
			_, _ = fmt.Fprintf(w, `<rss><channel><title>Independent</title>
			<item><title>Failed acquisition</title><guid>independent-failed</guid><pubDate>Sat, 03 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/failed.mp3" type="audio/mpeg"/></item>
			<item><title>Replacement episode</title><guid>independent-replace</guid><pubDate>Fri, 02 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/replacement.mp3" type="audio/mpeg"/></item>
			<item><title>Independent success</title><guid>independent-success</guid><pubDate>Thu, 01 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/success.mp3" type="audio/mpeg"/></item>
			</channel></rss>`, server.URL, server.URL, server.URL)
		case "/failed.mp3":
			if !failedMediaAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte("recovered audio"))
		case "/replacement.mp3":
			replacementRequests++
			_, _ = w.Write([]byte("replacement audio"))
		case "/success.mp3":
			_, _ = w.Write([]byte("independent audio"))
		case "/shared-recovered.mp3":
			_, _ = w.Write([]byte("shared audio"))
		case "/other-recovered.mp3":
			_, _ = w.Write([]byte("other audio"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := curation.Config{
		Sources: []curation.SourceFeed{
			{ID: "shared", URL: server.URL + "/shared.xml"},
			{ID: "independent", URL: server.URL + "/independent.xml"},
			{ID: "other", URL: server.URL + "/other.xml"},
		},
		Feeds: []curation.LogicalFeed{
			{ID: "first", Title: "First partition", Source: "shared", Order: curation.NewestFirst},
			{ID: "later", Title: "Later partition", Source: "shared", Order: curation.NewestFirst, Filter: curation.Filter{TitleContains: "later"}},
			{ID: "independent", Title: "Independent", Source: "independent", Order: curation.NewestFirst},
			{ID: "other", Title: "Other", Source: "other", Order: curation.NewestFirst},
		},
		Briefings: []curation.Briefing{{ID: "daily", Title: "Daily", Sections: []curation.BriefingSection{
			{Feed: "later", Order: curation.NewestFirst, Limit: 2},
			{Feed: "later", Order: curation.NewestFirst, Limit: 2},
			{Feed: "other", Order: curation.NewestFirst, Limit: 2},
			{Feed: "independent", Order: curation.NewestFirst, Limit: 3},
		}}},
	}
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device-config.toml")
	writeDeviceConfigFixture(t, configPath, cfg)
	installDeviceConfigForTest(t, root, configPath)

	resolver := media.Resolver{1: "first", 2: "independent"}
	replacementEpisode := catalog.Episode{
		FeedID: 2, GUID: "independent-replace", Title: "Replacement episode",
		PublishedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		Enclosure:   catalog.Enclosure{URL: server.URL + "/replacement.mp3", Type: "audio/mpeg"},
	}
	replacementPath := resolver.RelativePathFor(replacementEpisode)
	previousPaths := []string{
		"Podcasts/first/previous-later-one.mp3",
		"Podcasts/first/previous-later-two.mp3",
		"Podcasts/independent/previous-independent.mp3",
		"Podcasts/other/previous-other.mp3",
		replacementPath,
	}
	unrelatedMedia := "Podcasts/unrelated/old.mp3"
	previousPlaylists := map[string][]byte{
		"Playlists/Later partition.m3u8": []byte("#EXTM3U\n#EXTINF:60,Previous later partition\n../Podcasts/first/previous-later-one.mp3\n"),
		"Playlists/Other.m3u8":           []byte("#EXTM3U\n#EXTINF:60,Previous other source\n../Podcasts/other/previous-other.mp3\n"),
		"Playlists/Daily.m3u8": []byte("#EXTM3U\n" +
			"#EXTINF:60,Previous later one\n../Podcasts/first/previous-later-one.mp3\n" +
			"#EXTINF:60,Previous later two\n../Podcasts/first/previous-later-two.mp3\n" +
			"#EXTINF:60,Repeated later one\n../Podcasts/first/previous-later-one.mp3\n" +
			"#EXTINF:60,Previous other source\n../Podcasts/other/previous-other.mp3\n" +
			"#EXTINF:60,Previous independent\n../Podcasts/independent/previous-independent.mp3\n" +
			"#EXTINF:60,Replacement episode\n../" + replacementPath + "\n" +
			"#EXTINF:60,Unrelated managed media\n../" + unrelatedMedia + "\n" +
			"#EXTINF:60,Unowned media\n../Podcasts/first/unowned.mp3\n" +
			"#EXTINF:60,Traversal media\n../Podcasts/../outside.mp3\n" +
			"#EXTINF:60,Invalid relative media\nPodcasts/first/previous-later-one.mp3\n"),
	}
	for _, relative := range append(append([]string(nil), previousPaths...), "Podcasts/first/unowned.mp3", unrelatedMedia) {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		content := []byte("previous managed audio")
		if relative == replacementPath {
			content = []byte("old replacement audio")
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for relative, content := range previousPlaylists {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	managed := append([]string(nil), previousPaths...)
	managed = append(managed, unrelatedMedia)
	for relative := range previousPlaylists {
		managed = append(managed, relative)
	}
	layout := devicefs.Layout{Root: root}
	if err := os.WriteFile(layout.ManifestPath(), []byte(manifestContent(managed)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := layout.SaveMediaSignatures(map[string]string{replacementPath: "old-media-signature"}); err != nil {
		t.Fatal(err)
	}
	// The old managed files were written while "first" owned the shared
	// source's physical directory. Reordering the logical feeds changes the
	// current owner before the failed refresh.
	cfg.Feeds[0], cfg.Feeds[1] = cfg.Feeds[1], cfg.Feeds[0]
	writeDeviceConfigFixture(t, configPath, cfg)
	installDeviceConfigForTest(t, root, configPath)
	installedConfig, configErr := tomlconfig.Load(layout.ConfigPath())
	if configErr != nil || installedConfig.Feeds[0].ID != "later" {
		t.Fatalf("installed config order = %+v, error %v; want later partition first", installedConfig.Feeds, configErr)
	}
	settings := hostconfig.Default()
	settings.Cache.MaxSizeMiB = 0
	update := func() error {
		return runWithSettings([]string{"update", "-device-root", root}, server.Client(), settings)
	}

	err := update()
	if err == nil || commandExitCode(err) != 2 || !strings.Contains(err.Error(), "refresh feed") {
		t.Fatalf("mixed-failure update error = %v, want partial feed and media failures", err)
	}
	gotBriefing, err := os.ReadFile(filepath.Join(root, "Playlists", "Daily.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(gotBriefing), "Unowned media") || strings.Contains(string(gotBriefing), "unowned.mp3") {
		t.Fatalf("preserved briefing adopted unowned media: %q", gotBriefing)
	}
	for _, want := range []string{
		"Previous later one", "Previous later two", "Repeated later one", "Previous other source", "Previous independent", "Replacement episode",
	} {
		if !strings.Contains(string(gotBriefing), want) {
			t.Errorf("preserved briefing omitted %q: %q", want, gotBriefing)
		}
	}
	if strings.Count(string(gotBriefing), "previous-later-one.mp3") != 2 {
		t.Fatalf("repeated section track count = %d, want 2: %q", strings.Count(string(gotBriefing), "previous-later-one.mp3"), gotBriefing)
	}
	gotIndividual, err := os.ReadFile(filepath.Join(root, "Playlists", "Later partition.m3u8"))
	if err != nil || !strings.Contains(string(gotIndividual), "Previous later partition") || !strings.Contains(string(gotIndividual), "../Podcasts/first/previous-later-one.mp3") {
		t.Fatalf("individual later-partition playlist was not preserved: %q, error %v", gotIndividual, err)
	}
	expectedBriefing := strings.Replace(string(previousPlaylists["Playlists/Daily.m3u8"]),
		"#EXTINF:60,Unrelated managed media\n../"+unrelatedMedia+"\n"+
			"#EXTINF:60,Unowned media\n../Podcasts/first/unowned.mp3\n"+
			"#EXTINF:60,Traversal media\n../Podcasts/../outside.mp3\n"+
			"#EXTINF:60,Invalid relative media\nPodcasts/first/previous-later-one.mp3\n", "", 1)
	if string(gotBriefing) != expectedBriefing {
		t.Fatalf("preserved briefing sequence = %q, want validated prior sequence %q", gotBriefing, expectedBriefing)
	}
	for _, relative := range previousPaths {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative))); err != nil {
			t.Errorf("previous managed media %q was not retained: %v", relative, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(replacementPath))); err != nil || !strings.Contains(string(data), "replacement audio") {
		t.Errorf("valid replacement at protected path = %q, error %v", data, err)
	}
	if replacementRequests != 1 {
		t.Fatalf("replacement media requests = %d, want one successful replacement", replacementRequests)
	}
	if data, err := os.ReadFile(filepath.Join(root, "Playlists", "Independent.m3u8")); err != nil || !strings.Contains(string(data), "Independent success") || strings.Contains(string(data), "Failed acquisition") {
		t.Errorf("independent playlist did not retain successful sync while omitting failed media: %q, error %v", data, err)
	}
	manifest, err := os.ReadFile(layout.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, relative := range previousPaths {
		if !strings.Contains(string(manifest), relative) {
			t.Errorf("managed manifest lost retained media %q: %q", relative, manifest)
		}
	}
	if strings.Contains(string(manifest), "unowned.mp3") || strings.Contains(string(manifest), unrelatedMedia) {
		t.Fatalf("managed manifest retained unowned or unrelated media: %q", manifest)
	}
	signatures, err := layout.LoadMediaSignatures()
	if err != nil {
		t.Fatal(err)
	}
	if signatures[replacementPath] == "old-media-signature" || signatures[replacementPath] == "" {
		t.Fatalf("replacement signature = %q, want signature for stored replacement media", signatures[replacementPath])
	}

	sharedAvailable = true
	otherAvailable = true
	failedMediaAvailable = true
	if err := update(); err != nil {
		t.Fatalf("subsequent successful update did not recover: %v", err)
	}
	if replacementRequests != 1 {
		t.Fatalf("successful recovery redownloaded already replaced media: requests = %d", replacementRequests)
	}
	recovered, err := os.ReadFile(filepath.Join(root, "Playlists", "Daily.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(recovered), "#EXTINF:0,Recovered later partition\n") != 2 || !strings.Contains(string(recovered), "Failed acquisition") || !strings.Contains(string(recovered), "Recovered other source") {
		t.Fatalf("briefing did not resume normal generation after recovery: %q", recovered)
	}
}
