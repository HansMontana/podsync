package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestRefreshAndSyncCommandsUseDeviceStateAndStaging(t *testing.T) {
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
		Feeds:   []curation.LogicalFeed{{ID: "news", Source: "news", Order: curation.NewestFirst}},
	}
	writeDeviceConfigFixture(t, hostConfig, cfg)
	installDeviceConfigForTest(t, root, hostConfig)
	if err := run([]string{"refresh", "-device-root", root}); err != nil {
		t.Fatalf("refresh command failed: %v", err)
	}
	databaseBefore, err := os.ReadFile(filepath.Join(root, "Podsync", "podsync.db"))
	if err != nil {
		t.Fatal(err)
	}
	configBefore, err := os.ReadFile(filepath.Join(root, "Podsync", "podsync.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sync", "-d", root, "-n"}); err != nil {
		t.Fatalf("dry-run command failed: %v", err)
	}
	databaseAfter, err := os.ReadFile(filepath.Join(root, "Podsync", "podsync.db"))
	if err != nil {
		t.Fatal(err)
	}
	configAfter, err := os.ReadFile(filepath.Join(root, "Podsync", "podsync.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(databaseBefore, databaseAfter) || !bytes.Equal(configBefore, configAfter) {
		t.Fatal("dry-run modified device state")
	}
	if files, err := filepath.Glob(filepath.Join(root, "Podcasts", "news", "*")); err != nil || len(files) != 0 {
		t.Fatalf("dry-run changed device audio: %v, error %v", files, err)
	}
	var syncOutput bytes.Buffer
	restoreRuntime := setCommandRuntime(logging.New(&syncOutput), &syncOutput, false, nil, false)
	syncErr := run([]string{"sync", "-device-root", root})
	restoreRuntime()
	if syncErr != nil {
		t.Fatalf("sync command failed: %v", syncErr)
	}
	if !strings.Contains(syncOutput.String(), "Playlists written: 1") {
		t.Fatalf("sync counted the playlist progress-start event as a write:\n%s", syncOutput.String())
	}
	if err := run([]string{"status", "-device-root", root}); err != nil {
		t.Fatalf("status command failed without config: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Podsync", "podsync.toml")); err != nil {
		t.Fatalf("device config was not persisted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Playlists", "news.m3u8")); err != nil {
		t.Fatalf("playlist was not generated: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(root, "Podcasts", "news", "*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("got episode files %v, error %v", files, err)
	}
}

func TestUpdateSyncsPartialRefreshAndReturnsFailure(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken.xml" {
			http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/episode.mp3" {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("audio"))
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>News</title><item><title>Episode one</title><guid>one</guid><enclosure url="%s/episode.mp3" type="audio/mpeg" length="5"/></item></channel></rss>`, server.URL)
	}))
	defer server.Close()
	run := func(args []string) error { return runWithHTTPClient(args, server.Client()) }

	root := t.TempDir()
	hostConfig := filepath.Join(t.TempDir(), "config.toml")
	cfg := curation.Config{
		Sources: []curation.SourceFeed{
			{ID: "news", URL: server.URL + "/news.xml"},
			{ID: "broken", URL: server.URL + "/broken.xml"},
		},
		Feeds: []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst}},
	}
	writeDeviceConfigFixture(t, hostConfig, cfg)
	installDeviceConfigForTest(t, root, hostConfig)

	err := run([]string{"update", "-device-root", root})
	if err == nil {
		t.Fatal("partial update returned success")
	}
	if !strings.Contains(err.Error(), "refresh feed") {
		t.Fatalf("partial update returned unrelated error: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(root, "Podcasts", "news", "*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("partial update did not sync successful feed: %v, error %v", files, err)
	}
	playlists, err := filepath.Glob(filepath.Join(root, "Playlists", "*.m3u8"))
	if err != nil || len(playlists) != 1 {
		t.Fatalf("partial update did not write playlist: %v, error %v", playlists, err)
	}
}

func TestPendingSyncConfigurationIsRecoveredBeforeOpeningDevice(t *testing.T) {
	root := t.TempDir()
	layout := devicefs.Layout{Root: root}
	original := curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}}
	updated := []byte("" +
		"[[source]]\nid = \"news\"\nurl = \"https://example.com/news.xml\"\n\n" +
		"[[source]]\nid = \"sports\"\nurl = \"https://example.com/sports.xml\"\n\n" +
		"[[feed]]\nid = \"sports\"\nsource = \"sports\"\norder = \"newest_first\"\n")
	writeDeviceConfigFixture(t, layout.ConfigPath(), original)
	repository, err := sqlitecatalog.NewSQLiteRepository(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.Save(catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: "https://example.com/news.xml"}}}); err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layout.PendingSyncConfigPath(), updated, 0o644); err != nil {
		t.Fatal(err)
	}

	_, reopened, cfg, err := openDevice(root, "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if len(cfg.Sources) != 2 || len(cfg.Feeds) != 1 {
		t.Fatalf("recovered config has %d sources and %d feeds, want 2 and 1", len(cfg.Sources), len(cfg.Feeds))
	}
	current, err := reopened.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(current.Feeds) != 2 {
		t.Fatalf("recovered state has %d feeds, want 2", len(current.Feeds))
	}
	installed, err := os.ReadFile(layout.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, omitted := range []string{"archive =", "limit =", "unplayed_only =", "[feed.filter]", "artist ="} {
		if strings.Contains(string(installed), omitted) {
			t.Errorf("recovered configuration added omitted setting %q:\n%s", omitted, installed)
		}
	}
	if _, err := os.Stat(layout.PendingSyncConfigPath()); !os.IsNotExist(err) {
		t.Fatalf("pending sync configuration remains, error: %v", err)
	}
}

func TestStandalonePlaylistDoesNotPromoteUnrelatedPendingOwnership(t *testing.T) {
	root := t.TempDir()
	hostConfig := filepath.Join(t.TempDir(), "config.toml")
	cfg := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Source: "news", Order: curation.NewestFirst}},
	}
	writeDeviceConfigFixture(t, hostConfig, cfg)
	installDeviceConfigForTest(t, root, hostConfig)
	layout := devicefs.Layout{Root: root}
	if err := layout.SavePendingManagedPaths([]string{"Podcasts/old/episode.mp3"}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"playlist", "-device-root", root, "-id", "news"}); err != nil {
		t.Fatalf("playlist command failed: %v", err)
	}
	pending, err := layout.LoadPendingManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0] != "Podcasts/old/episode.mp3" {
		t.Fatalf("got pending ownership %v, want unrelated path preserved", pending)
	}
	managed, err := layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range managed {
		if path == "Podcasts/old/episode.mp3" {
			t.Fatal("standalone playlist promoted unrelated pending path")
		}
	}
}

func TestSyncRejectsExternalConfigWithoutChangingDeviceConfig(t *testing.T) {
	root := t.TempDir()
	original := curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}}
	originalPath := filepath.Join(t.TempDir(), "original.toml")
	writeDeviceConfigFixture(t, originalPath, original)
	installDeviceConfigForTest(t, root, originalPath)

	updated := curation.Config{Sources: []curation.SourceFeed{{ID: "sports", URL: "https://example.com/sports.xml"}}}
	updatedPath := filepath.Join(t.TempDir(), "updated.toml")
	writeDeviceConfigFixture(t, updatedPath, updated)
	deviceConfigPath := filepath.Join(root, "Podsync", "podsync.toml")
	before, err := os.ReadFile(deviceConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	err = run([]string{"sync", "-device-root", root, "-config", updatedPath})
	if err == nil || !strings.Contains(err.Error(), "flag provided but not defined: -config") {
		t.Fatalf("sync error = %v, want unsupported external config option", err)
	}
	after, err := os.ReadFile(deviceConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("rejected sync config option changed the installed device configuration")
	}
}
