package main

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCommandFlagAliasesShareValuesAndAppearTogetherInHelp(t *testing.T) {
	newSyncFlags := func(output *bytes.Buffer) (*commandFlags, *string, *string, *int64, *bool) {
		flags := newFlagSet("sync", "Usage: podsync sync [options]")
		deviceRoot := flags.StringOption("device-root", "d", "", "mounted device root")
		tempDir := flags.StringOption("temp-dir", "T", "", "host temporary directory")
		maxDownload := flags.Int64Option("max-download-mib", "m", 3072, "per-episode limit")
		dryRun := flags.BoolOption("dry-run", "n", false, "preview without changes")
		flags.AddAlias("no-action", "dry-run")
		flags.SetOutput(output)
		return flags, deviceRoot, tempDir, maxDownload, dryRun
	}

	tests := []struct {
		name            string
		args            []string
		wantDeviceRoot  string
		wantTempDir     string
		wantMaxDownload int64
		wantDryRun      bool
	}{
		{
			name:            "short options",
			args:            []string{"-d", "/media/ipod", "-T", "/tmp/podsync", "-m", "64", "-n"},
			wantDeviceRoot:  "/media/ipod",
			wantTempDir:     "/tmp/podsync",
			wantMaxDownload: 64,
			wantDryRun:      true,
		},
		{
			name:            "long options and no-action alias",
			args:            []string{"--device-root=/media/ipod", "--temp-dir=/tmp/podsync", "--max-download-mib=128", "--no-action"},
			wantDeviceRoot:  "/media/ipod",
			wantTempDir:     "/tmp/podsync",
			wantMaxDownload: 128,
			wantDryRun:      true,
		},
		{
			name:            "single dash long options remain accepted",
			args:            []string{"-device-root", "/media/ipod", "-temp-dir", "/tmp/podsync", "-max-download-mib", "256", "-dry-run"},
			wantDeviceRoot:  "/media/ipod",
			wantTempDir:     "/tmp/podsync",
			wantMaxDownload: 256,
			wantDryRun:      true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flags, deviceRoot, tempDir, maxDownload, dryRun := newSyncFlags(&bytes.Buffer{})
			if help, err := parseFlags(flags, test.args); err != nil || help {
				t.Fatalf("parseFlags() = help %v, error %v", help, err)
			}
			if *deviceRoot != test.wantDeviceRoot || *tempDir != test.wantTempDir || *maxDownload != test.wantMaxDownload || *dryRun != test.wantDryRun {
				t.Fatalf("parsed values: device=%q temp=%q max=%d dry-run=%v", *deviceRoot, *tempDir, *maxDownload, *dryRun)
			}
		})
	}

	var output bytes.Buffer
	flags, _, _, _, _ := newSyncFlags(&output)
	flags.Usage()
	for _, want := range []string{
		"-d, --device-root string",
		"-T, --temp-dir string",
		"-m, --max-download-mib int",
		"-n, --dry-run, --no-action",
		"-h, --help",
		"--quiet",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("help output does not contain %q:\n%s", want, output.String())
		}
	}
}

func TestCommandExitCodesDistinguishPartialAndFatalFailures(t *testing.T) {
	if got := commandExitCode(nil); got != 0 {
		t.Fatalf("success exit code = %d, want 0", got)
	}
	if got := commandExitCode(errors.New("fatal")); got != 1 {
		t.Fatalf("fatal exit code = %d, want 1", got)
	}
	if got := commandExitCode(partialCompletion(errors.New("one episode unavailable"))); got != 2 {
		t.Fatalf("partial exit code = %d, want 2", got)
	}
}

func TestGlobalQuietOptionCanAppearBeforeOrAfterCommand(t *testing.T) {
	for _, args := range [][]string{{"--quiet", "update"}, {"update", "--quiet"}} {
		filtered, quiet := parseGlobalOptions(args)
		if !quiet || !slices.Equal(filtered, []string{"update"}) {
			t.Errorf("parseGlobalOptions(%v) = %v, %v; want [update], true", args, filtered, quiet)
		}
	}
	filtered, quiet := parseGlobalOptions([]string{"update", "--config=--quiet"})
	if quiet || !slices.Equal(filtered, []string{"update", "--config=--quiet"}) {
		t.Fatalf("parseGlobalOptions preserved-value case = %v, %v", filtered, quiet)
	}
}
