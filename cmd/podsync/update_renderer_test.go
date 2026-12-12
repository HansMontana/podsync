package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/lipgloss/v2"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/charmbracelet/colorprofile"
	"github.com/creack/pty"
)

func TestUpdateRendererSelectionHonorsTTYAndOverrides(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		quiet        bool
		logAvailable bool
		stderrTTY    bool
		term         string
		want         bool
	}{
		{name: "interactive update", args: []string{"update"}, logAvailable: true, stderrTTY: true, term: "xterm-256color", want: true},
		{name: "redirected stderr", args: []string{"update"}, logAvailable: true, term: "xterm-256color"},
		{name: "dumb term", args: []string{"update"}, logAvailable: true, stderrTTY: true, term: "dumb"},
		{name: "empty term", args: []string{"update"}, logAvailable: true, stderrTTY: true},
		{name: "explicit dumb terminal", args: []string{"update", "--dumb-terminal"}, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
		{name: "explicit false keeps autodetection", args: []string{"update", "--dumb-terminal=false"}, logAvailable: true, stderrTTY: true, term: "xterm-256color", want: true},
		{name: "quiet overrides tty", args: []string{"update"}, quiet: true, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
		{name: "no log disables renderer", args: []string{"update"}, stderrTTY: true, term: "xterm-256color"},
		{name: "only update animates", args: []string{"sync"}, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := updateRendererEnabled(test.args, test.quiet, test.logAvailable, test.stderrTTY, test.term); got != test.want {
				t.Fatalf("updateRendererEnabled() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestRenderUpdateProgressFitsNarrowTerminalAndRetainsFinalLog(t *testing.T) {
	snapshot := updateProgressSnapshot{
		StartedAt:                  time.Now().Add(-time.Minute),
		LogPath:                    "/home/a-user/.local/state/podsync/logs/2026-12-12_080000_update_abcd1234.log",
		Stage:                      "Processing media",
		Device:                     "iPod Classic",
		FeedTotal:                  48,
		FeedsCompleted:             48,
		FeedsSucceeded:             47,
		FeedFailures:               1,
		Selected:                   1195,
		Compared:                   1195,
		ComparisonTotal:            1195,
		ComparisonComplete:         true,
		Plan:                       applicationdevice.PreparationSummary{OnDevice: 1042, CacheCandidates: 87, DownloadsNeeded: 66},
		CacheRetrieved:             84,
		NetworkDownloaded:          64,
		SharedMediaReuse:           3,
		ProcessingEpisodesComplete: 12,
		ProcessingOperationsDone:   15,
		ProcessingOperationsFailed: 1,
		CopiesCompleted:            151,
		CopiesTotal:                151,
		BatchCopiesCompleted:       12,
		BatchCopiesTotal:           20,
		CurrentBatch:               2,
		Warnings:                   3,
		WarningExamples:            []string{"Feed refresh failed: news", "Two episodes unavailable"},
		Finished:                   true,
		Outcome:                    "Update completed with warnings",
		Duration:                   4*time.Minute + 32*time.Second,
	}
	got := renderUpdateProgress(snapshot, 44, 9, "*", progress.New(progress.WithoutPercentage()), false, false)
	lines := strings.Split(got, "\n")
	if len(lines) > 9 {
		t.Fatalf("rendered %d lines for 9-row terminal:\n%s", len(lines), got)
	}
	for _, line := range lines {
		if width := lipgloss.Width(line); width > 44 {
			t.Errorf("line is %d columns in a 44-column terminal: %q", width, line)
		}
		if strings.ContainsRune(line, '\x1b') {
			t.Errorf("color-disabled output contains an escape: %q", line)
		}
	}
	if !strings.Contains(got, "Update completed with warnings") || !strings.Contains(got, "Log:") {
		t.Fatalf("final narrow layout omitted result or log path:\n%s", got)
	}
	if !strings.Contains(got, "Processing: 12 episodes | 15 ops | 1 failed") {
		t.Fatalf("final narrow layout omitted distinct processing counts:\n%s", got)
	}
	if !strings.Contains(got, "Files: 151 copied | 0 playlists | 0 deleted") {
		t.Fatalf("final narrow layout omitted completed file counts:\n%s", got)
	}
}

func TestUpdateProgressColorsUseTerminalPaletteWithoutSettingBackground(t *testing.T) {
	oldWriter := lipgloss.Writer
	writer := colorprofile.NewWriter(io.Discard, []string{"TERM=xterm-256color"})
	writer.Profile = colorprofile.ANSI
	lipgloss.Writer = writer
	defer func() { lipgloss.Writer = oldWriter }()

	snapshot := updateProgressSnapshot{Device: "iPod", Finished: true, Outcome: "Update completed with warnings", Warnings: 1}
	view := renderUpdateProgress(snapshot, 80, 24, "*", progress.New(progress.WithoutPercentage()), true, true)
	if !strings.Contains(view, "\x1b[") {
		t.Fatalf("terminal palette styling was not applied: %q", view)
	}
	if strings.Contains(view, "38;2;") || strings.Contains(view, "48;") {
		t.Fatalf("renderer forced RGB or background colors instead of using terminal palette: %q", view)
	}
}

func TestUpdateRendererUsesInlineScreenAndLeavesScrollbackUsable(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	previousStderr := os.Stderr
	os.Stderr = slave
	defer func() { os.Stderr = previousStderr }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")

	progressState := newUpdateProgress(time.Now(), "/home/test/.local/state/podsync/logs/update.log")
	renderer, err := startUpdateRenderer(progressState)
	if err != nil {
		t.Fatal(err)
	}
	progressState.Finish(nil)
	if err := renderer.Wait(); err != nil {
		t.Fatalf("progress renderer did not restore terminal: %v", err)
	}
	if _, err := io.WriteString(slave, "after-progress\n"); err != nil {
		t.Fatalf("write after renderer exit: %v", err)
	}
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(master)
	if err != nil && !errors.Is(err, syscall.EIO) {
		t.Fatal(err)
	}
	text := string(output)
	if !strings.Contains(text, "podsync") || !strings.Contains(text, "Log:") || !strings.Contains(text, "after-progress") {
		t.Fatalf("inline final view/scrollback marker missing from PTY output: %q", text)
	}
	if strings.Contains(text, "\x1b[?1049h") || strings.Contains(text, "\x1b[?1049l") {
		t.Fatalf("renderer used the alternate screen buffer: %q", text)
	}
}

func TestRunCLIUpdateDumbTerminalForcesAppendOnlyOutput(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	previousStderr := os.Stderr
	os.Stderr = slave
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	code := runCLI([]string{"update", "--device-root", t.TempDir(), "--dumb-terminal"})
	os.Stderr = previousStderr
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(master)
	if err != nil && !errors.Is(err, syscall.EIO) {
		t.Fatal(err)
	}
	if code != 1 {
		t.Fatalf("update with an empty synthetic device exit code = %d, want fatal 1", code)
	}
	if strings.ContainsRune(string(output), '\x1b') {
		t.Fatalf("--dumb-terminal emitted terminal control sequences: %q", output)
	}
	if !strings.Contains(string(output), "Starting podsync") {
		t.Fatalf("--dumb-terminal did not preserve append-only diagnostics: %q", output)
	}
}

func TestRunCLIQuietUpdateSuppressesInteractiveDiagnostics(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	previousStderr := os.Stderr
	os.Stderr = slave
	defer func() { os.Stderr = previousStderr }()
	stateHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("TERM", "xterm-256color")

	code := runCLI([]string{"update", "--device-root", t.TempDir(), "--quiet"})
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(master)
	if err != nil && !errors.Is(err, syscall.EIO) {
		t.Fatal(err)
	}
	if code != 1 || len(output) != 0 {
		t.Fatalf("quiet update exit/output = %d/%q, want fatal exit and empty stderr", code, output)
	}
	entries, err := os.ReadDir(filepath.Join(stateHome, "podsync", "logs"))
	if err != nil {
		t.Fatal(err)
	}
	if count := countLogs(entries); count != 1 {
		t.Fatalf("quiet update logs = %d, want one persistent log", count)
	}
}

func TestRunCLIUpdateRendersFinalFailureInline(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	previousStderr := os.Stderr
	os.Stderr = slave
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	deviceRoot := filepath.Join(t.TempDir(), "not-mounted")
	code := runCLI([]string{"update", "--device-root", deviceRoot})
	os.Stderr = previousStderr
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(master)
	if err != nil && !errors.Is(err, syscall.EIO) {
		t.Fatal(err)
	}
	text := string(output)
	if code != 1 || !strings.Contains(text, "Update failed") || !strings.Contains(text, "Log:") {
		t.Fatalf("inline update failure result (exit %d) = %q", code, text)
	}
	if strings.Contains(text, "\x1b[?1049h") {
		t.Fatalf("update switched to the alternate screen: %q", text)
	}
}
