package main

import (
	"context"
	"io"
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
	if err := run([]string{"daemon"}); err == nil || !strings.Contains(err.Error(), "unknown command") {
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

func TestUpdateHelpIncludesTerminalOutputOptions(t *testing.T) {
	help := captureStdout(t, func() error {
		return run([]string{"help", "update"})
	})
	if !strings.Contains(help, "-p, --plain") || !strings.Contains(help, "-q, --quiet") || strings.Contains(help, "--dumb-terminal") {
		t.Fatalf("update help omits terminal output options: %s", help)
	}
}

func TestCLIRenamedFlagsDoNotAcceptOldNames(t *testing.T) {
	for _, option := range []string{"-staging", "--staging", "-verify-media", "--verify-media"} {
		err := runWithSettings([]string{"sync", option, t.TempDir()}, nil, hostconfig.Default())
		if err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Errorf("sync %s was accepted or returned an unexpected error: %v", option, err)
		}
	}
	if err := runWithSettings([]string{"update", "--dumb-terminal"}, nil, hostconfig.Default()); err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
		t.Errorf("unreleased --dumb-terminal was accepted or returned an unexpected error: %v", err)
	}
}

func TestUsageTextUsesConsistentSpaceIndentation(t *testing.T) {
	text := usageText()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "\t") {
			t.Fatalf("usage line starts with a tab: %q", line)
		}
	}
	for _, command := range []string{"validate-device-config", "validate-host-config", "install-device-config", "install-host-config", "refresh", "update", "status", "verify", "sync", "version"} {
		if !strings.Contains(text, "  "+command) {
			t.Fatalf("usage text does not contain consistently indented command %q", command)
		}
	}
	if strings.Contains(text, "feed add") || strings.Contains(text, "feed remove") || strings.Contains(text, "validate-config") {
		t.Fatalf("usage text contains removed configuration commands:\n%s", text)
	}
}

func TestDeviceConfigCommandsUseHostSettingsOnlyWhenNeeded(t *testing.T) {
	if !commandUsesHostConfig([]string{"install-device-config", "-config", "device.toml"}) {
		t.Fatal("install-device-config does not load host configuration")
	}
	if commandUsesHostConfig([]string{"install-device-config", "-h"}) {
		t.Fatal("install-device-config help unexpectedly loads host configuration")
	}
	if commandUsesHostConfig([]string{"validate-host-config", "-config", "host.toml"}) || commandUsesHostConfig([]string{"install-host-config", "-config", "host.toml"}) {
		t.Fatal("host config commands unexpectedly load the existing host configuration")
	}
}

func TestReconcileCommandIsRemoved(t *testing.T) {
	if strings.Contains(usageText(), "\n  reconcile ") {
		t.Fatal("top-level help still lists reconcile")
	}
	if commandName([]string{"reconcile"}) != "unknown" {
		t.Fatalf("reconcile command name = %q, want unknown", commandName([]string{"reconcile"}))
	}
	for _, args := range [][]string{{"reconcile"}, {"help", "reconcile"}} {
		if err := runContext(context.Background(), args); err == nil {
			t.Errorf("runContext(%v) accepted a removed command or help topic", args)
		} else if !strings.Contains(err.Error(), "unknown") {
			t.Errorf("runContext(%v) error = %v, want unknown command/topic", args, err)
		}
	}
}

func TestFeedCommandGroupIsRemoved(t *testing.T) {
	if strings.Contains(usageText(), "\n  feed ") {
		t.Fatal("top-level help still lists the feed command group")
	}
	for _, args := range [][]string{{"feed"}, {"feed", "list"}, {"help", "feed"}} {
		if err := runContext(context.Background(), args); err == nil {
			t.Errorf("runContext(%v) accepted a removed command or help topic", args)
		} else if !strings.Contains(err.Error(), "unknown") {
			t.Errorf("runContext(%v) error = %v, want unknown command/topic", args, err)
		}
		if args[0] == "feed" && commandName(args) != "unknown" {
			t.Errorf("commandName(%v) = %q, want unknown", args, commandName(args))
		}
	}
	if commandUsesHostConfig([]string{"feed", "list"}) {
		t.Fatal("removed feed command group loads host configuration")
	}
}

func TestFeedEditingCommandsAreRemoved(t *testing.T) {
	if err := run([]string{"feed", "add", "-i", "news", "-u", "https://example.com/feed.xml"}); err == nil {
		t.Fatal("feed add command was accepted")
	}
	if err := run([]string{"feed", "remove", "-i", "news"}); err == nil {
		t.Fatal("feed remove command was accepted")
	}
	for _, command := range [][]string{{"validate-config", "--config", "device.toml"}, {"config", "install", "--config", "device.toml"}} {
		if err := run(command); err == nil {
			t.Errorf("removed configuration command %q was accepted", command[0])
		}
	}
	if err := run([]string{"help", "feed"}); err == nil {
		t.Fatal("removed feed help topic was accepted")
	}
}

func TestStandalonePlaylistCommandsAreRemoved(t *testing.T) {
	if strings.Contains(usageText(), "\n  playlist ") || strings.Contains(usageText(), "\n  briefing ") {
		t.Fatal("top-level help still lists standalone playlist commands")
	}
	for _, command := range []string{"playlist", "briefing"} {
		for _, args := range [][]string{{command}, {command, "--help"}, {"help", command}} {
			if err := runContext(context.Background(), args); err == nil {
				t.Errorf("runContext(%v) accepted a removed command or help topic", args)
			} else if !strings.Contains(err.Error(), "unknown") {
				t.Errorf("runContext(%v) error = %v, want unknown command/topic", args, err)
			}
		}
		if commandName([]string{command}) != "unknown" {
			t.Errorf("commandName(%q) = %q, want unknown", command, commandName([]string{command}))
		}
		if commandUsesHostConfig([]string{command}) {
			t.Errorf("removed %s command loads host configuration", command)
		}
	}
	for _, option := range []string{"-i", "--id"} {
		err := runWithSettings([]string{"sync", option, "news"}, nil, hostconfig.Default())
		if err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Errorf("sync %s was accepted or returned an unexpected error: %v", option, err)
		}
	}
}

func captureStdout(t *testing.T, run func() error) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = writer
	runErr := run()
	_ = writer.Close()
	os.Stdout = previous
	output, readErr := io.ReadAll(reader)
	_ = reader.Close()
	if runErr != nil {
		t.Fatal(runErr)
	}
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(output)
}
