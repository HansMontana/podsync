package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestUpdateExtractVideoAudioFlagAndReuseWithoutFlag(t *testing.T) {
	var mediaRequests atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/episode.mp3" {
			mediaRequests.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("video"))
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>News</title><link>https://example.com</link><description>News</description><item><title>Episode one</title><guid>one</guid><pubDate>Fri, 02 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/episode.mp3" type="audio/mpeg" length="5"/></item></channel></rss>`, server.URL)
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "device-config.toml")
	deviceConfig := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: server.URL + "/feed.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst}},
	}
	if err := tomlconfig.Save(configPath, deviceConfig); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	installDeviceConfigForTest(t, root, configPath)
	update := func(args ...string) error {
		return runWithSettings(append([]string{"update", "-device-root", root}, args...), server.Client(), hostconfig.Default())
	}

	if err := update(); err == nil || commandExitCode(err) != 2 {
		t.Fatalf("default update error = %v, want partial completion for unsupported video", err)
	}
	if mediaRequests.Load() != 1 {
		t.Fatalf("default update fetched episode %d times, want one", mediaRequests.Load())
	}
	manifestPath := filepath.Join(root, "Podsync", "managed-files.txt")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(manifest), "Podcasts/news/") {
		t.Fatalf("video response was managed without extraction: %s", manifest)
	}

	tools := t.TempDir()
	writeHostTestTool(t, filepath.Join(tools, "ffprobe"), "printf 'aac\\n'\n")
	writeHostTestTool(t, filepath.Join(tools, "ffmpeg"), "for output do :; done\nprintf extracted-audio > \"$output\"\n")
	t.Setenv("PATH", tools)
	if err := update("-e"); err != nil {
		t.Fatalf("video-audio extraction update failed: %v", err)
	}
	if mediaRequests.Load() != 2 {
		t.Fatalf("extraction update fetched episode %d times, want two total", mediaRequests.Load())
	}
	manifest, err = os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(manifest), "Podcasts/news/") || !strings.Contains(string(manifest), ".m4a") || strings.Contains(string(manifest), ".mp3") {
		t.Fatalf("manifest does not record extracted format: %s", manifest)
	}
	playlist, err := os.ReadFile(filepath.Join(root, "Playlists", "News.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(playlist), ".m4a") || strings.Contains(string(playlist), ".mp3") {
		t.Fatalf("playlist does not reference extracted format: %s", playlist)
	}
	var m4aPath string
	for _, path := range strings.Split(strings.TrimSpace(string(manifest)), "\n") {
		if strings.HasSuffix(path, ".m4a") {
			m4aPath = path
			break
		}
	}
	if m4aPath == "" {
		t.Fatalf("manifest does not contain extracted m4a path: %s", manifest)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(m4aPath))); err != nil {
		t.Fatal(err)
	}
	if err := runWithSettings([]string{"sync", "-d", root, "--extract-video-audio"}, server.Client(), hostconfig.Default()); err != nil {
		t.Fatalf("sync extraction flag failed: %v", err)
	}
	if mediaRequests.Load() != 2 {
		t.Fatalf("sync extraction fetched episode %d times, want two total with the cached original", mediaRequests.Load())
	}

	noTools := t.TempDir()
	t.Setenv("PATH", noTools)
	if err := update(); err != nil {
		t.Fatalf("later update without extraction or FFmpeg failed: %v", err)
	}
	if mediaRequests.Load() != 2 {
		t.Fatalf("later update redownloaded extracted media; requests = %d", mediaRequests.Load())
	}
}

func writeHostTestTool(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}
