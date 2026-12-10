package hostconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadDefaultUsesDefaultsWhenConfigIsMissing(t *testing.T) {
	configPath := testDefaultConfigPath(t)
	t.Setenv("PODSYNC_DEVICE_ROOT", "/environment/ipod")
	t.Setenv("PODSYNC_TEMP_DIR", "/environment/tmp")
	t.Setenv("PODSYNC_MAX_DOWNLOAD_MIB", "invalid")
	t.Setenv("PODSYNC_CACHE_MAX_MIB", "invalid")

	config, err := LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatalf("LoadDefault() created a missing host config, stat error = %v", err)
	}
	if config.Device.Root != "" || config.Temp.Directory != "" {
		t.Fatalf("default paths = device %q, temp %q", config.Device.Root, config.Temp.Directory)
	}
	if config.Downloads.MaxSizeMiB != 5120 {
		t.Fatalf("default download limit = %d MiB, want 5120", config.Downloads.MaxSizeMiB)
	}
	if config.Cache.MaxSizeMiB != 2048 {
		t.Fatalf("default cache limit = %d MiB, want 2048", config.Cache.MaxSizeMiB)
	}
	if got, err := config.CacheLimitBytes(); err != nil || got != 2<<30 {
		t.Fatalf("CacheLimitBytes() = %d, %v; want %d", got, err, int64(2<<30))
	}
	if got, err := config.DownloadLimitBytes(); err != nil || got != 5<<30 {
		t.Fatalf("DownloadLimitBytes() = %d, %v; want %d", got, err, int64(5<<30))
	}
}

func TestParseUsesDefaultsForOmittedHostSettings(t *testing.T) {
	config, err := Parse(strings.NewReader("[downloads]\nmax_size_mib = 4096\n"))
	if err != nil {
		t.Fatal(err)
	}
	if config.Device.Root != "" || config.Temp.Directory != "" {
		t.Fatalf("omitted host paths = device %q, temp %q", config.Device.Root, config.Temp.Directory)
	}
	if config.Downloads.MaxSizeMiB != 4096 || config.Cache.MaxSizeMiB != defaultMaxCacheMiB {
		t.Fatalf("parsed host config = %+v", config)
	}
}

func TestHostTemplateLoadsToBuiltInDefaults(t *testing.T) {
	path := filepath.Join("..", "..", "..", "configs", "host.template.toml")
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load(host template) returned error: %v", err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Fatalf("host template settings = %+v, want built-in defaults %+v", got, Default())
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(contents)
	for _, key := range []string{"root =", "directory =", "max_size_mib = 5120", "max_size_mib = 2048"} {
		if !strings.Contains(text, key) {
			t.Errorf("host template does not document %q", key)
		}
	}
	for _, oldKey := range []string{"[staging]", "staging =", "verify-media"} {
		if strings.Contains(text, oldKey) {
			t.Errorf("host template documents removed setting %q", oldKey)
		}
	}
}

func TestLoadDefaultFindsConfigIndependentOfWorkingDirectory(t *testing.T) {
	configPath := testDefaultConfigPath(t)
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte("[device]\nroot = \"/persisted/ipod\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())

	config, err := LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if config.Device.Root != "/persisted/ipod" {
		t.Fatalf("device root = %q, want config from user config directory", config.Device.Root)
	}
}

func TestCacheDirectoryUsesPlatformCacheRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	path, err := Default().CacheDirectory()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cacheRoot, "podsync", "episode-cache-v1")
	if path != want {
		t.Fatalf("CacheDirectory() = %q, want %q", path, want)
	}
}

func TestLoadDefaultIgnoresPodsyncEnvironmentVariables(t *testing.T) {
	configPath := testDefaultConfigPath(t)
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	contents := "" +
		"[device]\nroot = \"/config/ipod\"\n\n" +
		"[temp]\ndirectory = \"/config/tmp\"\n\n" +
		"[downloads]\nmax_size_mib = 4096\n\n" +
		"[cache]\nmax_size_mib = 1024\n"
	if err := os.WriteFile(configPath, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PODSYNC_DEVICE_ROOT", "/environment/ipod")
	t.Setenv("PODSYNC_TEMP_DIR", "/environment/tmp")
	t.Setenv("PODSYNC_MAX_DOWNLOAD_MIB", "8192")
	t.Setenv("PODSYNC_CACHE_MAX_MIB", "4096")

	config, err := LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if config.Device.Root != "/config/ipod" || config.Temp.Directory != "/config/tmp" {
		t.Fatalf("host config paths = device %q, temp %q", config.Device.Root, config.Temp.Directory)
	}
	if config.Downloads.MaxSizeMiB != 4096 {
		t.Fatalf("host config download limit = %d MiB, want 4096", config.Downloads.MaxSizeMiB)
	}
	if config.Cache.MaxSizeMiB != 1024 {
		t.Fatalf("host config cache limit = %d MiB, want 1024", config.Cache.MaxSizeMiB)
	}
}

func TestLoadRejectsUnknownKeysAndInvalidConfiguredValues(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
	}{
		{name: "unknown key", content: "[device]\nroots = \"/ipod\"\n"},
		{name: "relative device root", content: "[device]\nroot = \"ipod\"\n"},
		{name: "relative temp path", content: "[temp]\ndirectory = \"tmp\"\n"},
		{name: "zero download limit", content: "[downloads]\nmax_size_mib = 0\n"},
		{name: "negative download limit", content: "[downloads]\nmax_size_mib = -1\n"},
		{name: "overflowing download limit", content: "[downloads]\nmax_size_mib = 8796093022208\n"},
		{name: "negative cache limit", content: "[cache]\nmax_size_mib = -1\n"},
		{name: "overflowing cache limit", content: "[cache]\nmax_size_mib = 8796093022208\n"},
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

func TestLoadUsesTempSectionAndRejectsStagingSection(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		wantErr bool
	}{
		{name: "temp section", content: "[temp]\ndirectory = \"/config/tmp\"\n"},
		{name: "old staging section", content: "[staging]\ndirectory = \"/config/staging\"\n", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(test.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); (err != nil) != test.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}

func TestLoadAllowsDisabledCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[cache]\nmax_size_mib = 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := config.CacheLimitBytes(); err != nil || got != 0 {
		t.Fatalf("CacheLimitBytes() = %d, %v; want disabled cache", got, err)
	}
}

func TestLoadDefaultIgnoresInvalidPodsyncEnvironmentLimits(t *testing.T) {
	testDefaultConfigPath(t)
	t.Setenv("PODSYNC_MAX_DOWNLOAD_MIB", "not-a-number")
	t.Setenv("PODSYNC_CACHE_MAX_MIB", "not-a-number")
	if _, err := LoadDefault(); err != nil {
		t.Fatalf("LoadDefault() should ignore legacy environment values: %v", err)
	}
}

func testDefaultConfigPath(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	configDirectory, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(configDirectory, "podsync", "config.toml")
}
