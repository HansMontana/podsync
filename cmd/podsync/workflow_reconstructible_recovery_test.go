package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestUpdatePreservesReconstructibleSectionAfterAnotherSectionMediaFailure(t *testing.T) {
	failedSourceAvailable := false
	failedEpisodeAvailable := false
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.xml":
			if !failedSourceAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, `<rss><channel><title>Feed A</title><item><title>Recovered A episode</title><guid>a-current</guid><pubDate>Sat, 03 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/a-current.mp3" type="audio/mpeg"/></item></channel></rss>`, server.URL)
		case "/b.xml":
			_, _ = fmt.Fprintf(w, `<rss><channel><title>Feed B</title>
			<item><title>B unavailable acquisition</title><guid>b-failed</guid><pubDate>Sat, 03 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/b-failed.mp3" type="audio/mpeg"/></item>
			<item><title>B successful update</title><guid>b-success</guid><pubDate>Fri, 02 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/b-success.mp3" type="audio/mpeg"/></item>
			</channel></rss>`, server.URL, server.URL)
		case "/b-failed.mp3":
			if !failedEpisodeAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte("recovered B audio"))
		case "/b-success.mp3", "/a-current.mp3":
			_, _ = w.Write([]byte("audio"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device-config.toml")
	cfg := curation.Config{
		Sources: []curation.SourceFeed{
			{ID: "a", URL: server.URL + "/a.xml"},
			{ID: "b", URL: server.URL + "/b.xml"},
		},
		Feeds: []curation.LogicalFeed{
			{ID: "a", Title: "Feed A", Source: "a", Order: curation.NewestFirst},
			{ID: "b", Title: "Feed B", Source: "b", Order: curation.NewestFirst},
		},
		Briefings: []curation.Briefing{{ID: "daily", Title: "Daily", Sections: []curation.BriefingSection{
			{Feed: "a", Order: curation.NewestFirst, Limit: 1},
			{Feed: "b", Order: curation.NewestFirst, Limit: 2},
		}}},
		Trash: &curation.TrashConfig{Limit: 10},
	}
	writeDeviceConfigFixture(t, configPath, cfg)
	installDeviceConfigForTest(t, root, configPath)

	previousMedia := "Podcasts/a/previous-a.mp3"
	previousFeedPlaylist := "Playlists/Feed A.m3u8"
	previousBriefing := "Playlists/Daily.m3u8"
	previousContent := []byte("#EXTM3U\n#EXTINF:60,Previous A episode\n../" + previousMedia + "\n")
	for relative, content := range map[string][]byte{
		previousMedia:        []byte("previous A audio"),
		previousFeedPlaylist: previousContent,
		previousBriefing:     previousContent,
	} {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	layout := devicefs.Layout{Root: root}
	managed := []string{previousMedia, previousFeedPlaylist, previousBriefing}
	if err := os.WriteFile(layout.ManifestPath(), []byte(manifestContent(managed)), 0o644); err != nil {
		t.Fatal(err)
	}
	const previousSignature = "previous-a-signature"
	if err := layout.SaveMediaSignatures(map[string]string{previousMedia: previousSignature}); err != nil {
		t.Fatal(err)
	}
	settings := hostconfig.Default()
	settings.Cache.MaxSizeMiB = 0
	update := func() error {
		return runWithSettings([]string{"update", "-device-root", root}, server.Client(), settings)
	}

	err := update()
	if err == nil || commandExitCode(err) != 2 || !strings.Contains(err.Error(), "selected episodes could not be prepared") {
		t.Fatalf("mixed recovery update error = %v, want partial feed and acquisition failures", err)
	}
	daily, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(previousBriefing)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Previous A episode", "B successful update"} {
		if !strings.Contains(string(daily), want) {
			t.Errorf("partially updated briefing omitted %q: %q", want, daily)
		}
	}
	if strings.Contains(string(daily), "B unavailable acquisition") {
		t.Fatalf("briefing retained unavailable selected media: %q", daily)
	}
	feedPlaylist, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(previousFeedPlaylist)))
	if err != nil || string(feedPlaylist) != string(previousContent) {
		t.Fatalf("reconstructible failed-feed playlist = %q, error %v", feedPlaylist, err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(previousMedia))); err != nil {
		t.Fatalf("previous A media was not retained: %v", err)
	}
	manifest, err := os.ReadFile(layout.ManifestPath())
	if err != nil || !strings.Contains(string(manifest), previousMedia) {
		t.Fatalf("managed manifest lost previous A media: %q, error %v", manifest, err)
	}
	if err := devicefs.VerifyManagedFiles(root, strings.Split(strings.TrimSpace(string(manifest)), "\n")); err != nil {
		t.Fatalf("managed manifest includes an invalid path: %v", err)
	}
	signatures, err := layout.LoadMediaSignatures()
	if err != nil || signatures[previousMedia] != previousSignature {
		t.Fatalf("previous A delivery signature = %q, error %v", signatures[previousMedia], err)
	}
	trashPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "Trash.m3u8"))
	if err != nil || strings.Contains(string(trashPlaylist), previousMedia) {
		t.Fatalf("preserved A media entered Trash playlist: %q, error %v", trashPlaylist, err)
	}
	trashState, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range trashState.Entries {
		if entry.Relative == previousMedia {
			t.Fatalf("preserved A media entered Trash state: %+v", trashState)
		}
	}

	failedSourceAvailable = true
	failedEpisodeAvailable = true
	if err := update(); err != nil {
		t.Fatalf("subsequent successful recovery failed: %v", err)
	}
	recovered, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(previousBriefing)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Recovered A episode", "B unavailable acquisition", "B successful update"} {
		if !strings.Contains(string(recovered), want) {
			t.Errorf("fully recovered briefing omitted %q: %q", want, recovered)
		}
	}
}
