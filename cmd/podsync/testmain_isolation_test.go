package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
)

const inheritedConfigSentinelEnv = "PODSYNC_TEST_INHERITED_CONFIG_SENTINEL"

func TestTestMainIsolatesInheritedXDGConfigHome(t *testing.T) {
	if sentinelPath := os.Getenv(inheritedConfigSentinelEnv); sentinelPath != "" {
		testInheritedConfigIsolationChild(t, sentinelPath)
		return
	}

	externalHome := t.TempDir()
	externalConfigHome := filepath.Join(externalHome, "config")
	sentinelPath := filepath.Join(externalConfigHome, "podsync", "config.toml")
	if err := os.MkdirAll(filepath.Dir(sentinelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := []byte("[G029_EXTERNAL_CONFIG_SENTINEL]\nvalue = true\n")
	if err := os.WriteFile(sentinelPath, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}

	command := exec.Command(os.Args[0], "-test.run=^TestTestMainIsolatesInheritedXDGConfigHome$")
	command.Env = make([]string, 0, len(os.Environ())+3)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "HOME=") ||
			strings.HasPrefix(entry, "XDG_CONFIG_HOME=") ||
			strings.HasPrefix(entry, inheritedConfigSentinelEnv+"=") {
			continue
		}
		command.Env = append(command.Env, entry)
	}
	command.Env = append(command.Env,
		"HOME="+externalHome,
		"XDG_CONFIG_HOME="+externalConfigHome,
		inheritedConfigSentinelEnv+"="+sentinelPath,
	)
	output, commandErr := command.CombinedOutput()

	after, readErr := os.ReadFile(sentinelPath)
	if readErr != nil {
		t.Fatalf("read synthetic external config after child test: %v", readErr)
	}
	if !bytes.Equal(after, sentinel) {
		t.Fatalf("synthetic external config changed: got %q, want %q", after, sentinel)
	}
	if commandErr != nil {
		t.Fatalf("isolated test subprocess failed: %v\n%s", commandErr, output)
	}
}

func testInheritedConfigIsolationChild(t *testing.T, sentinelPath string) {
	t.Helper()
	defaultPath, err := hostconfig.DefaultPath()
	if err != nil {
		t.Fatalf("resolve default host config path: %v", err)
	}
	if filepath.Clean(defaultPath) == filepath.Clean(sentinelPath) {
		t.Fatalf("default host config resolved to the inherited external sentinel: %s", defaultPath)
	}

	previousDetector := invocationPotentialDeviceRoots
	invocationPotentialDeviceRoots = func() ([]string, error) { return nil, nil }
	t.Cleanup(func() { invocationPotentialDeviceRoots = previousDetector })
	invocationTestLogDirectory(t)
	deviceRoot := t.TempDir()
	_, _, stderr := runCLIWithCapturedStreams(t, []string{"status", "--device-root", deviceRoot})
	if strings.Contains(stderr, "G029_EXTERNAL_CONFIG_SENTINEL") {
		t.Fatalf("default CLI invocation consulted inherited external config: %s", stderr)
	}
	if !strings.Contains(stderr, "database schema is incompatible") {
		t.Fatalf("default CLI invocation did not reach the isolated test device: %s", stderr)
	}

	overrideHome := t.TempDir()
	var overridePath string
	if runtime.GOOS == "darwin" {
		t.Setenv("HOME", overrideHome)
		overridePath = filepath.Join(overrideHome, "Library", "Application Support", "podsync", "config.toml")
	} else {
		t.Setenv("XDG_CONFIG_HOME", overrideHome)
		overridePath = filepath.Join(overrideHome, "podsync", "config.toml")
	}
	if err := os.MkdirAll(filepath.Dir(overridePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overridePath, []byte("[downloads]\nmax_size_mib = 4096\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	overriddenPath, err := hostconfig.DefaultPath()
	if err != nil {
		t.Fatalf("resolve deliberately overridden host config path: %v", err)
	}
	if filepath.Clean(overriddenPath) != filepath.Clean(overridePath) {
		t.Fatalf("deliberate config override resolved to %q, want %q", overriddenPath, overridePath)
	}
	config, err := hostconfig.LoadDefault()
	if err != nil {
		t.Fatalf("load deliberately overridden host config: %v", err)
	}
	if config.Downloads.MaxSizeMiB != 4096 {
		t.Fatalf("deliberate host config override was ignored: max download size = %d", config.Downloads.MaxSizeMiB)
	}
}
