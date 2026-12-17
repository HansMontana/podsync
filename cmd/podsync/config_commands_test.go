package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestInstallDeviceConfigFormatsOnlyExplicitValuesAndReconcilesSources(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device.toml")
	input := []byte("" +
		"# keep this in the working copy only\n" +
		"[[source]]\nid = \"news\"\nurl = \"https://example.com/news.xml\"\n\n" +
		"[[feed]]\nid = \"news\"\ntitle = \"News\"\nsource = \"news\"\norder = \"newest_first\"\narchive = false\nunplayed_only = false\n")
	if err := os.WriteFile(configPath, input, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"install-device-config", "-device-root", root, "-config", configPath}); err != nil {
		t.Fatalf("install-device-config failed: %v", err)
	}

	installedPath := filepath.Join(root, "Podsync", "podsync.toml")
	got, err := tomlconfig.Load(installedPath)
	if err != nil {
		t.Fatalf("load installed configuration: %v", err)
	}
	if len(got.Sources) != 1 || got.Sources[0].ID != "news" || len(got.Feeds) != 1 || got.Feeds[0].Order != curation.NewestFirst {
		t.Fatalf("installed configuration = %+v", got)
	}
	installedBytes, err := os.ReadFile(installedPath)
	if err != nil {
		t.Fatal(err)
	}
	installedText := string(installedBytes)
	if strings.Contains(installedText, "keep this") {
		t.Fatal("installation retained comments")
	}
	for _, key := range []string{"archive = false", "unplayed_only = false"} {
		if !strings.Contains(installedText, key) {
			t.Errorf("installation omitted explicitly set value %q:\n%s", key, installedText)
		}
	}
	for _, key := range []string{"limit =", "[feed.filter]", "artist ="} {
		if strings.Contains(installedText, key) {
			t.Errorf("installation added omitted setting %q:\n%s", key, installedText)
		}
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
	if len(state.Feeds) != 1 || state.Feeds[0].URL != "https://example.com/news.xml" {
		t.Fatalf("reconciled device feeds = %+v", state.Feeds)
	}
}

func TestInstallDeviceConfigRequiresConfigPath(t *testing.T) {
	err := run([]string{"install-device-config", "-device-root", t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "-config is required") {
		t.Fatalf("install-device-config error = %v, want required config path", err)
	}
}

func TestValidateDeviceTemplateWithoutDeviceOrNetwork(t *testing.T) {
	path := filepath.Join("..", "..", "configs", "device.template.toml")
	if err := run([]string{"validate-device-config", "--config", path}); err != nil {
		t.Fatalf("validate-device-config rejected the offline template: %v", err)
	}
}

func TestInstallDeviceConfigValidatesBeforeTouchingDevice(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "invalid.toml")
	if err := os.WriteFile(configPath, []byte("[[source]]\nid = \"news\"\nurl = \"not-a-url\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"install-device-config", "-device-root", root, "-config", configPath}); err == nil {
		t.Fatal("install-device-config accepted invalid configuration")
	}
	if _, err := os.Stat(filepath.Join(root, "Podsync")); !os.IsNotExist(err) {
		t.Fatalf("invalid installation touched device state, stat error = %v", err)
	}
}

func TestReservedLogicalFeedIDIsRejectedByValidationAndInstallation(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "reserved-feed.toml")
	input := []byte("" +
		"[[source]]\nid = \"source\"\nurl = \"https://example.com/feed.xml\"\n\n" +
		"[[feed]]\nid = \"primary\"\nsource = \"source\"\norder = \"newest_first\"\n\n" +
		"[[feed]]\nid = \"feed-1\"\nsource = \"source\"\norder = \"newest_first\"\n")
	if err := os.WriteFile(configPath, input, 0o644); err != nil {
		t.Fatal(err)
	}

	validationErr := run([]string{"validate-device-config", "--config", configPath})
	if validationErr == nil || !strings.Contains(validationErr.Error(), `"feed-1"`) || !strings.Contains(validationErr.Error(), "legacy media directory") {
		t.Errorf("validate-device-config error = %v, want actionable reserved-ID validation error", validationErr)
	}

	deviceRoot := t.TempDir()
	deviceState := filepath.Join(deviceRoot, "Podsync")
	if err := os.MkdirAll(deviceState, 0o755); err != nil {
		t.Fatal(err)
	}
	markerPath := filepath.Join(deviceState, "preserve-me")
	if err := os.WriteFile(markerPath, []byte("existing device state"), 0o644); err != nil {
		t.Fatal(err)
	}
	installErr := run([]string{"install-device-config", "--device-root", deviceRoot, "--config", configPath})
	if installErr == nil || !strings.Contains(installErr.Error(), `"feed-1"`) || !strings.Contains(installErr.Error(), "legacy media directory") {
		t.Errorf("install-device-config error = %v, want same reserved-ID validation error", installErr)
	}
	marker, err := os.ReadFile(markerPath)
	if err != nil || string(marker) != "existing device state" {
		t.Fatalf("invalid installation changed existing device data to %q, read error = %v", marker, err)
	}
	for _, path := range []string{filepath.Join(deviceState, "podsync.toml"), filepath.Join(deviceState, "podsync.db")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("invalid installation created device state %q, stat error = %v", path, err)
		}
	}
}

func TestInstallingConfigWithoutSourceRetainsCatalogHistory(t *testing.T) {
	root := t.TempDir()
	initialPath := filepath.Join(t.TempDir(), "initial.toml")
	initial := curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}}
	writeDeviceConfigFixture(t, initialPath, initial)
	installDeviceConfigForTest(t, root, initialPath)

	repository, err := sqlitecatalog.NewSQLiteRepository(filepath.Join(root, "Podsync", "podsync.db"))
	if err != nil {
		t.Fatal(err)
	}
	state, err := repository.Load()
	if err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	state.Episodes = append(state.Episodes, catalog.Episode{
		FeedID: state.Feeds[0].ID,
		GUID:   "episode-1",
		Title:  "Retained episode",
		Enclosure: catalog.Enclosure{
			URL:  "https://example.com/episode.mp3",
			Type: "audio/mpeg",
		},
	})
	if err := repository.Save(state); err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	emptyPath := filepath.Join(t.TempDir(), "empty.toml")
	if err := os.WriteFile(emptyPath, []byte("# no configured sources\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"install-device-config", "-device-root", root, "-config", emptyPath}); err != nil {
		t.Fatalf("installing configuration without sources failed: %v", err)
	}

	repository, err = sqlitecatalog.NewReadOnlySQLiteRepository(filepath.Join(root, "Podsync", "podsync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state, err = repository.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Feeds) != 1 || len(state.Episodes) != 1 || state.Episodes[0].GUID != "episode-1" {
		t.Fatalf("installing config pruned catalog history: %+v", state)
	}
}

func TestDeviceCommandsRejectExternalConfigOverrides(t *testing.T) {
	root := t.TempDir()
	installed := curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}}
	installedPath := filepath.Join(t.TempDir(), "installed.toml")
	writeDeviceConfigFixture(t, installedPath, installed)
	if err := run([]string{"install-device-config", "-device-root", root, "-config", installedPath}); err != nil {
		t.Fatalf("install-device-config failed: %v", err)
	}

	externalPath := filepath.Join(t.TempDir(), "external.toml")
	external := curation.Config{Sources: []curation.SourceFeed{{ID: "sports", URL: "https://example.com/sports.xml"}}}
	writeDeviceConfigFixture(t, externalPath, external)
	deviceConfigPath := filepath.Join(root, "Podsync", "podsync.toml")
	before, err := os.ReadFile(deviceConfigPath)
	if err != nil {
		t.Fatal(err)
	}

	commands := [][]string{
		{"reconcile"}, {"refresh"}, {"update"}, {"sync"}, {"status"}, {"verify"},
		{"playlist", "-id", "news"}, {"briefing", "-id", "daily"}, {"feed", "list"},
	}
	for _, command := range commands {
		args := append(append([]string{}, command...), "-device-root", root, "-config", externalPath)
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			err := run(args)
			if err == nil || !strings.Contains(err.Error(), "flag provided but not defined: -config") {
				t.Fatalf("command error = %v, want unsupported external config option", err)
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

func TestInstallHostConfigValidatesAndFormatsAtPersistentPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	configPath := filepath.Join(t.TempDir(), "host.toml")
	input := []byte("# host comment\n[downloads]\nmax_size_mib = 4096\n")
	if err := os.WriteFile(configPath, input, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"validate-host-config", "--config", configPath}); err != nil {
		t.Fatalf("validate-host-config failed: %v", err)
	}
	if err := run([]string{"install-host-config", "--config", configPath}); err != nil {
		t.Fatalf("install-host-config failed: %v", err)
	}
	destination, err := hostconfig.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	text := string(installed)
	if strings.Contains(text, "host comment") || strings.Contains(text, "max_size_mib = 2048") || strings.Contains(text, "root =") {
		t.Fatalf("installed host config contains comments or omitted defaults:\n%s", text)
	}
	config, err := hostconfig.Load(destination)
	if err != nil {
		t.Fatal(err)
	}
	if config.Downloads.MaxSizeMiB != 4096 || config.Cache.MaxSizeMiB != 2048 {
		t.Fatalf("installed host config = %+v", config)
	}
	invalidInput := filepath.Join(t.TempDir(), "invalid-host.toml")
	if err := os.WriteFile(invalidInput, []byte("[downloads]\nmax_size_mib = 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"install-host-config", "--config", invalidInput}); err == nil {
		t.Fatal("install-host-config accepted an invalid host configuration")
	}
	afterFailure, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterFailure) != string(installed) {
		t.Fatal("invalid host config changed the installed configuration")
	}
}

func TestInstallHostConfigCanReplaceInvalidExistingConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	destination, err := hostconfig.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("[unknown]\nkey = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	validInput := filepath.Join(t.TempDir(), "host.toml")
	if err := os.WriteFile(validInput, []byte("[cache]\nmax_size_mib = 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"install-host-config", "--config", validInput}); err != nil {
		t.Fatalf("install-host-config could not replace invalid current config: %v", err)
	}
	config, err := hostconfig.Load(destination)
	if err != nil || config.Cache.MaxSizeMiB != 0 {
		t.Fatalf("installed config = %+v, error %v", config, err)
	}
}

func installDeviceConfigForTest(t *testing.T, root, configPath string) {
	t.Helper()
	if err := run([]string{"install-device-config", "-device-root", root, "-config", configPath}); err != nil {
		t.Fatalf("install device config: %v", err)
	}
}
