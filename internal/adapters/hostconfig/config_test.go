package hostconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultUsesDefaultsWhenConfigIsMissing(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("PODSYNC_DEVICE_ROOT", "")
	t.Setenv("PODSYNC_STAGING", "")
	t.Setenv("PODSYNC_MAX_DOWNLOAD_MIB", "")

	config, err := LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if config.Device.Root != "" || config.Staging.Directory != "" {
		t.Fatalf("default paths = device %q, staging %q", config.Device.Root, config.Staging.Directory)
	}
	if config.Downloads.MaxSizeMiB != 5120 {
		t.Fatalf("default download limit = %d MiB, want 5120", config.Downloads.MaxSizeMiB)
	}
	if got, err := config.DownloadLimitBytes(); err != nil || got != 5<<30 {
		t.Fatalf("DownloadLimitBytes() = %d, %v; want %d", got, err, int64(5<<30))
	}
}

func TestLoadDefaultEnvironmentOverridesHostConfig(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	configPath := filepath.Join(configHome, "podsync", "config.toml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	contents := "" +
		"[device]\nroot = \"/config/ipod\"\n\n" +
		"[staging]\ndirectory = \"/config/staging\"\n\n" +
		"[downloads]\nmax_size_mib = 4096\n"
	if err := os.WriteFile(configPath, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PODSYNC_DEVICE_ROOT", "/environment/ipod")
	t.Setenv("PODSYNC_STAGING", "/environment/staging")
	t.Setenv("PODSYNC_MAX_DOWNLOAD_MIB", "8192")

	config, err := LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if config.Device.Root != "/environment/ipod" || config.Staging.Directory != "/environment/staging" {
		t.Fatalf("environment path overrides = device %q, staging %q", config.Device.Root, config.Staging.Directory)
	}
	if config.Downloads.MaxSizeMiB != 8192 {
		t.Fatalf("environment download limit = %d MiB, want 8192", config.Downloads.MaxSizeMiB)
	}
}

func TestLoadRejectsUnknownKeysAndInvalidConfiguredValues(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
	}{
		{name: "unknown key", content: "[device]\nroots = \"/ipod\"\n"},
		{name: "relative device root", content: "[device]\nroot = \"ipod\"\n"},
		{name: "relative staging path", content: "[staging]\ndirectory = \"staging\"\n"},
		{name: "zero download limit", content: "[downloads]\nmax_size_mib = 0\n"},
		{name: "negative download limit", content: "[downloads]\nmax_size_mib = -1\n"},
		{name: "overflowing download limit", content: "[downloads]\nmax_size_mib = 8796093022208\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(test.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Fatal("Load() accepted invalid host config")
			}
		})
	}
}

func TestLoadDefaultRejectsInvalidEnvironmentDownloadLimit(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PODSYNC_MAX_DOWNLOAD_MIB", "not-a-number")
	if _, err := LoadDefault(); err == nil {
		t.Fatal("LoadDefault() accepted an invalid PODSYNC_MAX_DOWNLOAD_MIB")
	}
}
