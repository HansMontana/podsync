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

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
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
	writeDeviceConfigFixture(t, configPath, deviceConfig)

	tempDirectory := filepath.Join(t.TempDir(), "host-temp")
	settings := hostconfig.Default()
	settings.Device.Root = t.TempDir()
	settings.Temp.Directory = tempDirectory
	settings.Downloads.MaxSizeMiB = 1

	if err := runWithSettings([]string{"install-device-config", "-c", configPath}, server.Client(), settings); err != nil {
		t.Fatalf("install with host device-root default failed: %v", err)
	}
	err := runWithSettings([]string{"update"}, server.Client(), settings)
	if err == nil || !strings.Contains(err.Error(), "download exceeds the maximum allowed size") {
		t.Fatalf("update with host download limit error = %v, want size-limit error", err)
	}
	if _, err := os.Stat(filepath.Join(settings.Device.Root, "Podsync", "podsync.db")); err != nil {
		t.Fatalf("host device-root default was not used: %v", err)
	}
	if entries, err := os.ReadDir(tempDirectory); err != nil || len(entries) != 0 {
		t.Fatalf("temporary directory after failed update has entries %v, error %v", entries, err)
	}

	cliDeviceRoot := t.TempDir()
	cliTempDirectory := filepath.Join(t.TempDir(), "cli-temp")
	if err := runWithSettings([]string{"install-device-config", "-device-root", cliDeviceRoot, "-config", configPath}, server.Client(), settings); err != nil {
		t.Fatalf("install with CLI device-root override failed: %v", err)
	}
	if err := runWithSettings([]string{"update", "-d", cliDeviceRoot, "-T", cliTempDirectory, "-m", "2"}, server.Client(), settings); err != nil {
		t.Fatalf("CLI overrides for device root, temporary directory, and download limit failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cliDeviceRoot, "Podsync", "managed-files.txt")); err != nil {
		t.Fatalf("CLI device-root override was not used: %v", err)
	}
	if entries, err := os.ReadDir(tempDirectory); err != nil || len(entries) != 0 {
		t.Fatalf("temporary directory after successful update has entries %v, error %v", entries, err)
	}
	if entries, err := os.ReadDir(cliTempDirectory); err != nil || len(entries) != 0 {
		t.Fatalf("CLI temporary directory after successful update has entries %v, error %v", entries, err)
	}
}

func TestSyncDefaultTempDirectoryStaysOffDevice(t *testing.T) {
	root := t.TempDir()
	layout := devicefs.Layout{Root: root}
	writeDeviceConfigFixture(t, layout.ConfigPath(), curation.Config{})
	settings := hostconfig.Default()
	settings.Device.Root = root
	settings.Temp.Directory = ""

	t.Run("device default rejected before creation", func(t *testing.T) {
		t.Setenv("TMPDIR", root)
		err := runWithSettings([]string{"sync"}, nil, settings)
		if err == nil || !strings.Contains(err.Error(), "temporary directory must be outside the device root") {
			t.Fatalf("sync error = %v, want device-local temporary directory rejection", err)
		}
		entries, readErr := os.ReadDir(root)
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "podsync-temp-") {
				t.Fatalf("staging directory created despite rejection: %s", entry.Name())
			}
		}
	})

	t.Run("symlink default rejected", func(t *testing.T) {
		linkParent := t.TempDir()
		link := filepath.Join(linkParent, "device-temp")
		if err := os.Symlink(root, link); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TMPDIR", link)
		err := runWithSettings([]string{"sync"}, nil, settings)
		if err == nil || !strings.Contains(err.Error(), "temporary directory must be outside the device root") {
			t.Fatalf("sync error = %v, want symlink-resolved device-local rejection", err)
		}
		entries, readErr := os.ReadDir(root)
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "podsync-temp-") {
				t.Fatalf("staging directory created despite rejection: %s", entry.Name())
			}
		}
	})

	t.Run("host default succeeds and cleans owned staging", func(t *testing.T) {
		hostTemp := t.TempDir()
		stale := filepath.Join(hostTemp, "unowned-stale-file")
		if err := os.WriteFile(stale, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TMPDIR", hostTemp)
		if err := runWithSettings([]string{"sync"}, nil, settings); err != nil {
			t.Fatalf("sync with host TMPDIR failed: %v", err)
		}
		entries, err := os.ReadDir(hostTemp)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != filepath.Base(stale) {
			t.Fatalf("host temp entries after sync = %v, want only preserved sentinel", entries)
		}
	})

	t.Run("dry run does not validate or create default staging", func(t *testing.T) {
		t.Setenv("TMPDIR", root)
		if err := runWithSettings([]string{"sync", "--dry-run"}, nil, settings); err != nil {
			t.Fatalf("dry run with device-local TMPDIR failed: %v", err)
		}
	})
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
