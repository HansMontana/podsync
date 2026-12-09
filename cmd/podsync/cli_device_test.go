package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
)

func TestValidateTempDirectoryRejectsDevicePaths(t *testing.T) {
	root := t.TempDir()
	if err := validateTempDirectory(root, filepath.Join(root, "temp")); err == nil {
		t.Fatal("validateTempDirectory() accepted a device path")
	}
	if err := validateTempDirectory(root, t.TempDir()); err != nil {
		t.Fatalf("validateTempDirectory() rejected a host path: %v", err)
	}
	link := filepath.Join(t.TempDir(), "temp-link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if err := validateTempDirectory(root, link); err == nil {
		t.Fatal("validateTempDirectory() accepted a symlink into the device")
	}
}

func TestValidateCacheDirectoryKeepsCacheOffDevice(t *testing.T) {
	root := t.TempDir()
	if err := validateCacheDirectory(root, filepath.Join(root, "cache")); err == nil {
		t.Fatal("validateCacheDirectory() accepted a cache directory on the device")
	}
	if err := validateCacheDirectory(root, t.TempDir()); err != nil {
		t.Fatalf("validateCacheDirectory() rejected a host cache directory: %v", err)
	}
}

func TestPrepareTempDirectoryPreservesParentFilesAndUsesRunDirectory(t *testing.T) {
	parent := t.TempDir()
	stale := filepath.Join(parent, "podsync-download-stale")
	if err := os.WriteFile(stale, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	runDir, err := prepareTempDirectory(parent)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(runDir) != parent {
		t.Fatalf("run directory %q is not under %q", runDir, parent)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("stale temporary file was removed, error: %v", err)
	}
	if err := os.RemoveAll(runDir); err != nil {
		t.Fatal(err)
	}
}

func TestLoadPlaybackRecordsAllowsMissingTagCache(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".rockbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	records, warnings, err := loadPlaybackRecords(devicefs.Layout{Root: root})
	if err != nil {
		t.Fatalf("loadPlaybackRecords() returned error: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("got warnings %+v", warnings)
	}
	if len(records) != 0 {
		t.Fatalf("got records %+v", records)
	}
}

func TestStatusTreatsIncompleteTagCacheAsUnknownPlayback(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".rockbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".rockbox", "database_idx.tcd"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	records, warnings, err := loadPlaybackRecords(devicefs.Layout{Root: root})
	if err != nil {
		t.Fatalf("loadPlaybackRecords() rejected incomplete TagCache data: %v", err)
	}
	if len(records) != 0 || len(warnings) != 1 {
		t.Fatalf("got records=%+v warnings=%+v", records, warnings)
	}
}

func TestCLIHelpAndUnknownCommandUsage(t *testing.T) {
	if err := run([]string{"--help"}); err != nil {
		t.Fatalf("top-level help returned error: %v", err)
	}
	if err := run([]string{"help", "sync"}); err != nil {
		t.Fatalf("command help returned error: %v", err)
	}
	err := run([]string{"not-a-command"})
	if err == nil || !strings.Contains(err.Error(), "Usage: podsync") {
		t.Fatalf("unknown command error did not include usage: %v", err)
	}
}

func TestDaemonCommandIsRemoved(t *testing.T) {
	if strings.Contains(usageText(), "daemon") {
		t.Fatal("top-level help still lists daemon")
	}
	if err := run([]string{"daemon"}); err == nil || !strings.Contains(err.Error(), `unknown command "daemon"`) {
		t.Fatalf("daemon command error = %v, want unknown command", err)
	}
}

func TestVersionText(t *testing.T) {
	if got, want := versionText(), "podsync dev"; got != want {
		t.Fatalf("versionText() = %q, want %q", got, want)
	}
	for _, option := range []string{"-V", "--version"} {
		if err := runContext(context.Background(), []string{option}); err != nil {
			t.Errorf("runContext(%q) returned error: %v", option, err)
		}
	}
}

func TestCLIRejectsUnexpectedArguments(t *testing.T) {
	if err := run([]string{"status", "unexpected"}); err == nil {
		t.Fatal("status accepted an unexpected argument")
	}
	if err := run([]string{"help", "sync", "unexpected"}); err == nil {
		t.Fatal("help accepted an unexpected argument")
	}
}

func TestCLIRenamedFlagsDoNotAcceptOldNames(t *testing.T) {
	for _, option := range []string{"-staging", "--staging", "-verify-media", "--verify-media"} {
		err := runWithSettings([]string{"sync", option, t.TempDir()}, nil, hostconfig.Default())
		if err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Errorf("sync %s was accepted or returned an unexpected error: %v", option, err)
		}
	}
}

func TestUsageTextUsesConsistentSpaceIndentation(t *testing.T) {
	text := usageText()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "\t") {
			t.Fatalf("usage line starts with a tab: %q", line)
		}
	}
	for _, command := range []string{"config", "validate-config", "reconcile", "refresh", "update", "status", "verify", "feed", "playlist", "briefing", "sync", "version"} {
		if !strings.Contains(text, "  "+command) {
			t.Fatalf("usage text does not contain consistently indented command %q", command)
		}
	}
}

func TestConfigInstallUsesHostConfigUnlessShowingHelp(t *testing.T) {
	if !commandUsesHostConfig([]string{"config", "install", "-config", "device.toml"}) {
		t.Fatal("config install does not load host configuration")
	}
	if commandUsesHostConfig([]string{"config", "install", "-h"}) {
		t.Fatal("config install help unexpectedly loads host configuration")
	}
	if commandUsesHostConfig([]string{"config"}) {
		t.Fatal("config help unexpectedly loads host configuration")
	}
}
