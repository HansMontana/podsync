package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestConfigInstallWritesDeviceConfigAndReconcilesSources(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device.toml")
	want := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst}},
	}
	if err := tomlconfig.Save(configPath, want); err != nil {
		t.Fatal(err)
	}

	if err := run([]string{"config", "install", "-device-root", root, "-config", configPath}); err != nil {
		t.Fatalf("config install failed: %v", err)
	}

	got, err := tomlconfig.Load(filepath.Join(root, "Podsync", "podsync.toml"))
	if err != nil {
		t.Fatalf("load installed configuration: %v", err)
	}
	if len(got.Sources) != 1 || len(got.Feeds) != 1 {
		t.Fatalf("installed configuration = %+v, want %+v", got, want)
	}
	source, feed := got.Sources[0], got.Feeds[0]
	wantSource, wantFeed := want.Sources[0], want.Feeds[0]
	if source.ID != wantSource.ID || source.URL != wantSource.URL || feed.ID != wantFeed.ID || feed.Title != wantFeed.Title || feed.Source != wantFeed.Source || feed.Order != wantFeed.Order {
		t.Fatalf("installed configuration = %+v, want %+v", got, want)
	}

	repository, err := sqlitecatalog.NewReadOnlySQLiteRepository(filepath.Join(root, "Podsync", "podsync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state, err := repository.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Feeds) != 1 || state.Feeds[0].URL != want.Sources[0].URL {
		t.Fatalf("reconciled device feeds = %+v, want source %q", state.Feeds, want.Sources[0].URL)
	}
}

func TestConfigInstallRequiresConfigPath(t *testing.T) {
	err := run([]string{"config", "install", "-device-root", t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "-config is required") {
		t.Fatalf("config install error = %v, want required config path", err)
	}
}

func TestConfigInstallValidatesBeforeTouchingDevice(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "invalid.toml")
	if err := os.WriteFile(configPath, []byte("[[source]]\nid = \"news\"\nurl = \"not-a-url\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"config", "install", "-device-root", root, "-config", configPath}); err == nil {
		t.Fatal("config install accepted invalid configuration")
	}
	if _, err := os.Stat(filepath.Join(root, "Podsync")); !os.IsNotExist(err) {
		t.Fatalf("invalid installation touched device state, stat error = %v", err)
	}
}

func TestDeviceCommandsRejectExternalConfigOverrides(t *testing.T) {
	root := t.TempDir()
	installed := curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}}
	installedPath := filepath.Join(t.TempDir(), "installed.toml")
	if err := tomlconfig.Save(installedPath, installed); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"config", "install", "-device-root", root, "-config", installedPath}); err != nil {
		t.Fatalf("config install failed: %v", err)
	}

	externalPath := filepath.Join(t.TempDir(), "external.toml")
	external := curation.Config{Sources: []curation.SourceFeed{{ID: "sports", URL: "https://example.com/sports.xml"}}}
	if err := tomlconfig.Save(externalPath, external); err != nil {
		t.Fatal(err)
	}
	deviceConfigPath := filepath.Join(root, "Podsync", "podsync.toml")
	before, err := os.ReadFile(deviceConfigPath)
	if err != nil {
		t.Fatal(err)
	}

	commands := [][]string{
		{"reconcile"}, {"refresh"}, {"update"}, {"sync"}, {"status"}, {"verify"},
		{"playlist", "-id", "news"}, {"briefing", "-id", "daily"},
		{"feed", "list"}, {"feed", "add", "-id", "sports", "-url", "https://example.com/sports.xml"}, {"feed", "remove", "-id", "news"},
	}
	for _, command := range commands {
		args := append(append([]string{}, command...), "-device-root", root, "-config", externalPath)
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			err := run(args)
			if err == nil || !strings.Contains(err.Error(), "flag provided but not defined: -config") {
				t.Fatalf("command error = %v, want unsupported -config option", err)
			}
		})
	}

	after, err := os.ReadFile(deviceConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("rejected external config options changed installed device configuration")
	}
}

func installDeviceConfigForTest(t *testing.T, root, configPath string) {
	t.Helper()
	if err := run([]string{"config", "install", "-device-root", root, "-config", configPath}); err != nil {
		t.Fatalf("install device config: %v", err)
	}
}
