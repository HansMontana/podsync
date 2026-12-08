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
	"time"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestUpdateUsesHostDownloadLimitAndCLIOverride(t *testing.T) {
	const audioSize = 3 * (1 << 20) / 2
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/episode.mp3" {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(bytes.Repeat([]byte("a"), audioSize))
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>News</title><link>https://example.com</link><description>News</description><item><title>Episode one</title><guid>one</guid><pubDate>Fri, 02 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/episode.mp3" type="audio/mpeg" length="%d"/></item></channel></rss>`, server.URL, audioSize)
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

	staging := filepath.Join(t.TempDir(), "host-staging")
	settings := hostconfig.Default()
	settings.Device.Root = t.TempDir()
	settings.Staging.Directory = staging
	settings.Downloads.MaxSizeMiB = 1

	if err := runWithSettings([]string{"config", "install", "-config", configPath}, server.Client(), settings); err != nil {
		t.Fatalf("install with host device-root default failed: %v", err)
	}
	err := runWithSettings([]string{"update"}, server.Client(), settings)
	if err == nil || !strings.Contains(err.Error(), "download exceeds the maximum allowed size") {
		t.Fatalf("update with host download limit error = %v, want size-limit error", err)
	}
	if _, err := os.Stat(filepath.Join(settings.Device.Root, "Podsync", "podsync.db")); err != nil {
		t.Fatalf("host device-root default was not used: %v", err)
	}
	if entries, err := os.ReadDir(staging); err != nil || len(entries) != 0 {
		t.Fatalf("staging directory after failed update has entries %v, error %v", entries, err)
	}

	cliDeviceRoot := t.TempDir()
	cliStaging := filepath.Join(t.TempDir(), "cli-staging")
	if err := runWithSettings([]string{"config", "install", "-device-root", cliDeviceRoot, "-config", configPath}, server.Client(), settings); err != nil {
		t.Fatalf("install with CLI device-root override failed: %v", err)
	}
	if err := runWithSettings([]string{"update", "-device-root", cliDeviceRoot, "-staging", cliStaging, "-max-download-mib", "2"}, server.Client(), settings); err != nil {
		t.Fatalf("CLI overrides for device root, staging, and download limit failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cliDeviceRoot, "Podsync", "managed-files.txt")); err != nil {
		t.Fatalf("CLI device-root override was not used: %v", err)
	}
	if entries, err := os.ReadDir(staging); err != nil || len(entries) != 0 {
		t.Fatalf("staging directory after successful update has entries %v, error %v", entries, err)
	}
	if entries, err := os.ReadDir(cliStaging); err != nil || len(entries) != 0 {
		t.Fatalf("CLI staging directory after successful update has entries %v, error %v", entries, err)
	}
}

func TestMediaDownloadHTTPClientUsesLongBoundedTimeout(t *testing.T) {
	client := &http.Client{Timeout: 10 * time.Minute}
	mediaClient := mediaDownloadHTTPClient(client)
	if mediaClient.Timeout != 2*time.Hour {
		t.Fatalf("media timeout = %s, want 2h", mediaClient.Timeout)
	}
	if client.Timeout != 10*time.Minute {
		t.Fatalf("original HTTP client timeout changed to %s", client.Timeout)
	}

	longerClient := mediaDownloadHTTPClient(&http.Client{Timeout: 3 * time.Hour})
	if longerClient.Timeout != 3*time.Hour {
		t.Fatalf("longer caller timeout was reduced to %s", longerClient.Timeout)
	}
}
