package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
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
	if help := captureStdout(t, func() error { return run(nil) }); !strings.Contains(help, "Usage: podsync <command>") {
		t.Fatalf("no-argument help = %q, want top-level usage on stdout", help)
	}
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

func TestCommandHelpUsesConciseUsageAndSeparateOptionSections(t *testing.T) {
	tests := []struct {
		command     string
		description string
		hasOptions  bool
	}{
		{"validate-device-config", "Validate device configuration without changing a device or fetching feeds.", true},
		{"validate-host-config", "Validate host configuration without installing it.", true},
		{"install-device-config", "Install device configuration and reconcile its source feeds.", true},
		{"install-host-config", "Install host configuration in the OS user configuration directory.", true},
		{"refresh", "Reconcile and refresh all source feeds in the installed device configuration.", true},
		{"update", "Refresh feeds, sync selected media, and verify the device.", true},
		{"status", "Show feed, episode, and playback counts.", true},
		{"verify", "Verify manifest-managed device files without changing them.", true},
		{"sync", "Apply the installed device configuration's selected audio, playlists, and managed-file cleanup.", true},
		{"version", "Show the podsync version.", false},
	}
	for _, test := range tests {
		t.Run(test.command, func(t *testing.T) {
			help, err := commandHelpText(test.command)
			if err != nil {
				t.Fatal(err)
			}
			wantUsage := "Usage: podsync " + test.command
			if test.hasOptions {
				wantUsage += " [options]"
			} else if test.command == "version" {
				wantUsage += " or podsync -V, --version"
			}
			if !strings.HasPrefix(help, wantUsage+"\n\n"+test.description) {
				t.Fatalf("help does not start with concise usage and command description:\n%s", help)
			}
			if !strings.Contains(help, "\n\nGlobal options:\n") ||
				!strings.Contains(help, "-q, --quiet") {
				t.Fatalf("help omits the separate global options section:\n%s", help)
			}
			if test.command == "version" {
				if strings.Contains(help, "-h, --help") || strings.Contains(help, "version --help") {
					t.Fatalf("version help advertises an unsupported help option:\n%s", help)
				}
			} else if !strings.Contains(help, "-h, --help") {
				t.Fatalf("help omits the command help option:\n%s", help)
			}
			if strings.Contains(help, "\t") {
				t.Fatalf("help contains tab indentation:\n%s", help)
			}
			if test.hasOptions {
				options := strings.Index(help, "\n\nOptions:\n")
				global := strings.Index(help, "\n\nGlobal options:\n")
				if options < 0 || global < options {
					t.Fatalf("command options are missing or not separated from global options:\n%s", help)
				}
			} else if strings.Contains(help, "Options:") {
				t.Fatalf("help contains an empty Options section:\n%s", help)
			}
		})
	}
}

func TestCommandHelpDocumentsImportantOptionBehavior(t *testing.T) {
	syncHelp, err := commandHelpText("sync")
	if err != nil {
		t.Fatal(err)
	}
	updateHelp, err := commandHelpText("update")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		help        string
		option      string
		description string
	}{
		{syncHelp, "-d, --device-root PATH", "mounted iPod root"},
		{syncHelp, "-T, --temp-dir PATH", "host parent directory for temporary staging files"},
		{syncHelp, "-m, --max-download-mib MiB", "maximum media download size per episode"},
		{syncHelp, "-n, --dry-run, --no-action", "without downloading media or applying device changes"},
		{syncHelp, "-r, --repair-metadata", "fill missing podcast metadata fields"},
		{syncHelp, "-e, --extract-video-audio", "video responses for audio-declared feeds"},
		{syncHelp, "-p, --plain", "append-only diagnostics without inline progress or terminal styling"},
		{updateHelp, "-p, --plain", "append-only diagnostics without inline progress or terminal styling"},
	} {
		found := false
		for _, line := range strings.Split(test.help, "\n") {
			if strings.Contains(line, test.option) {
				found = true
				if !strings.Contains(line, test.description) {
					t.Errorf("help line for %q omits description %q: %s", test.option, test.description, line)
				}
				if strings.HasSuffix(test.option, " PATH") && strings.Count(line, "PATH") != 1 {
					t.Errorf("help line for %q repeats its value placeholder: %s", test.option, line)
				}
				if strings.HasSuffix(test.option, " MiB") && strings.Count(line, "MiB") != 1 {
					t.Errorf("help line for %q repeats its value placeholder: %s", test.option, line)
				}
				break
			}
		}
		if !found {
			t.Errorf("help omits option %q:\n%s", test.option, test.help)
		}
	}
}

func TestConfigurationCommandHelpMarksConfigRequired(t *testing.T) {
	for _, command := range []string{
		"validate-device-config",
		"validate-host-config",
		"install-device-config",
		"install-host-config",
	} {
		t.Run(command, func(t *testing.T) {
			help, err := commandHelpText(command)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, line := range strings.Split(help, "\n") {
				if strings.Contains(line, "-c, --config PATH") {
					found = true
					if !strings.Contains(line, "required") {
						t.Errorf("config option is not marked required: %s", line)
					}
					break
				}
			}
			if !found {
				t.Fatalf("help omits required -c, --config PATH:\n%s", help)
			}
		})
	}
}

func TestHelpGuidanceUsesSupportedRoutes(t *testing.T) {
	usage := usageText()
	if !strings.Contains(usage, `"podsync help <command>"`) ||
		!strings.Contains(usage, `"podsync <command> --help"`) {
		t.Fatalf("usage omits supported command help routes:\n%s", usage)
	}
	if strings.Contains(usage, "version --help") {
		t.Fatalf("usage advertises unsupported version --help:\n%s", usage)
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
