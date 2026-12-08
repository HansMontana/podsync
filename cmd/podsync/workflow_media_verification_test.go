package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/metadata"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
	"github.com/bogem/id3v2/v2"
)

func TestMediaVerificationIsOptInForSyncAndUpdate(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/episode.mp3" {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("audio"))
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>News</title><link>https://example.com</link><description>News</description><item><title>Episode one</title><guid>one</guid><pubDate>Fri, 02 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/episode.mp3" type="audio/mpeg" length="5"/></item></channel></rss>`, server.URL)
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
	files, err := filepath.Glob(filepath.Join(root, "Podcasts", "news", "*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("got episode files %v, error %v", files, err)
	}
	episodePath := files[0]
	removeEpisodeTitle(t, episodePath)

	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("default sync failed: %v", err)
	}
	assertEpisodeNeedsNormalization(t, episodePath, true)

	if err := run([]string{"update", "-device-root", root}); err != nil {
		t.Fatalf("default update failed: %v", err)
	}
	assertEpisodeNeedsNormalization(t, episodePath, true)

	if err := run([]string{"sync", "-device-root", root, "-verify-media"}); err != nil {
		t.Fatalf("verified sync failed: %v", err)
	}
	assertEpisodeNeedsNormalization(t, episodePath, false)

	removeEpisodeTitle(t, episodePath)
	if err := run([]string{"update", "-device-root", root, "-verify-media"}); err != nil {
		t.Fatalf("verified update failed: %v", err)
	}
	assertEpisodeNeedsNormalization(t, episodePath, false)
}

func removeEpisodeTitle(t *testing.T, path string) {
	t.Helper()
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	tag.SetTitle("")
	if err := tag.Save(); err != nil {
		t.Fatal(err)
	}
	if err := tag.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertEpisodeNeedsNormalization(t *testing.T, path string, want bool) {
	t.Helper()
	needs, err := metadata.NeedsNormalization(path, catalog.Episode{Title: "Episode one"})
	if err != nil {
		t.Fatal(err)
	}
	if needs != want {
		t.Fatalf("NeedsNormalization() = %v, want %v", needs, want)
	}
}
