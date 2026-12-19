package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

type twoHostEpisode struct {
	guid      string
	title     string
	published time.Time
}

type twoHostSyncEnvironment struct {
	root           string
	home           string
	configHome     string
	cacheHome      string
	stateHome      string
	tempDirectory  string
	configPath     string
	cacheDirectory string
	logDirectory   string
}

func newTwoHostSyncEnvironment(t *testing.T, name string) *twoHostSyncEnvironment {
	t.Helper()
	root := t.TempDir()
	return &twoHostSyncEnvironment{
		root:          root,
		home:          filepath.Join(root, name, "home"),
		configHome:    filepath.Join(root, name, "config"),
		cacheHome:     filepath.Join(root, name, "cache"),
		stateHome:     filepath.Join(root, name, "state"),
		tempDirectory: filepath.Join(root, name, "tmp"),
	}
}

func (host *twoHostSyncEnvironment) installHostConfig(t *testing.T, deviceRoot string, cacheMiB int64) hostconfig.Config {
	t.Helper()
	host.activate(t)
	configPath, err := hostconfig.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	contents := fmt.Sprintf("[device]\nroot = %q\n\n[temp]\ndirectory = %q\n\n[downloads]\nmax_size_mib = 64\n\n[cache]\nmax_size_mib = %d\n", deviceRoot, host.tempDirectory, cacheMiB)
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := hostconfig.LoadDefault()
	if err != nil {
		t.Fatalf("load %s host config: %v", host.root, err)
	}
	if settings.Device.Root != deviceRoot || settings.Temp.Directory != host.tempDirectory || settings.Cache.MaxSizeMiB != cacheMiB {
		t.Fatalf("loaded host settings = %+v; want device %q, temp %q and cache %d MiB", settings, deviceRoot, host.tempDirectory, cacheMiB)
	}
	host.configPath = configPath
	host.cacheDirectory, err = settings.CacheDirectory()
	if err != nil {
		t.Fatal(err)
	}
	host.logDirectory, err = logging.LogDirectory(runtime.GOOS, host.home, host.stateHome)
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func (host *twoHostSyncEnvironment) activate(t *testing.T) {
	t.Helper()
	for _, directory := range []string{host.home, host.configHome, host.cacheHome, host.stateHome, host.tempDirectory} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", host.home)
	t.Setenv("XDG_CONFIG_HOME", host.configHome)
	t.Setenv("XDG_CACHE_HOME", host.cacheHome)
	t.Setenv("XDG_STATE_HOME", host.stateHome)
	t.Setenv("TMPDIR", host.tempDirectory)
}

func assertTwoHostLocationsAreSeparate(t *testing.T, hostA, hostB *twoHostSyncEnvironment) {
	t.Helper()
	for _, location := range []struct {
		name string
		a    string
		b    string
	}{
		{name: "home", a: hostA.home, b: hostB.home},
		{name: "host config", a: hostA.configPath, b: hostB.configPath},
		{name: "cache", a: hostA.cacheDirectory, b: hostB.cacheDirectory},
		{name: "state", a: hostA.stateHome, b: hostB.stateHome},
		{name: "state/log", a: hostA.logDirectory, b: hostB.logDirectory},
		{name: "temporary", a: hostA.tempDirectory, b: hostB.tempDirectory},
	} {
		if filepath.Clean(location.a) == filepath.Clean(location.b) {
			t.Errorf("host A and B share %s path %q", location.name, location.a)
		}
	}
}

func assertTwoHostInvocationLog(t *testing.T, host *twoHostSyncEnvironment) {
	t.Helper()
	entries, err := os.ReadDir(host.logDirectory)
	if err != nil || countLogs(entries) == 0 {
		t.Fatalf("host invocation log directory %q has entries %v, error %v", host.logDirectory, entries, err)
	}
}

func loadTwoHostCatalog(t *testing.T, layout devicefs.Layout) catalog.Catalog {
	t.Helper()
	repository, err := sqlitecatalog.NewSQLiteRepository(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	state, loadErr := repository.Load()
	closeErr := repository.Close()
	if loadErr != nil || closeErr != nil {
		t.Fatalf("load/close device catalog: load error %v, close error %v", loadErr, closeErr)
	}
	return state
}

func readTwoHostPlaylist(t *testing.T, deviceRoot, name string) []byte {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(deviceRoot, "Playlists", name))
	if err != nil {
		t.Fatalf("read device playlist %q: %v", name, err)
	}
	return contents
}

func twoHostPlaylistPaths(contents []byte) []string {
	var result []string
	scanner := bufio.NewScanner(strings.NewReader(string(contents)))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "../Podcasts/") {
			result = append(result, path.Clean(strings.TrimPrefix(line, "../")))
		}
	}
	return result
}

func twoHostContains(paths []string, target string) bool {
	for _, candidate := range paths {
		if candidate == target {
			return true
		}
	}
	return false
}

func twoHostTrashContains(entries []devicefs.TrashEntry, target string) bool {
	for _, entry := range entries {
		if entry.Relative == target {
			return true
		}
	}
	return false
}

func twoHostMediaFiles(t *testing.T, directory string) int {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("read host cache %q: %v", directory, err)
	}
	count := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".media") {
			count++
		}
	}
	return count
}

func assertTwoHostFile(t *testing.T, filePath, want string) {
	t.Helper()
	contents, err := os.ReadFile(filePath)
	if err != nil || string(contents) != want {
		t.Fatalf("file %q = %q, error %v; want %q", filePath, contents, err, want)
	}
}

func assertTwoHostFileContains(t *testing.T, filePath, want string) {
	t.Helper()
	contents, err := os.ReadFile(filePath)
	if err != nil || !bytes.Contains(contents, []byte(want)) {
		t.Fatalf("file %q does not contain %q, read error %v", filePath, want, err)
	}
}
