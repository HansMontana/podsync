package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/curation"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
)

func TestUpdateRendererSelectionHonorsTTYAndOverrides(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		quiet        bool
		plain        bool
		logAvailable bool
		stderrTTY    bool
		term         string
		want         bool
	}{
		{name: "interactive update", args: []string{"update"}, logAvailable: true, stderrTTY: true, term: "xterm-256color", want: true},
		{name: "redirected stderr", args: []string{"update"}, logAvailable: true, term: "xterm-256color"},
		{name: "dumb term", args: []string{"update"}, logAvailable: true, stderrTTY: true, term: "dumb"},
		{name: "empty term", args: []string{"update"}, logAvailable: true, stderrTTY: true},
		{name: "plain output", args: []string{"update"}, plain: true, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
		{name: "quiet overrides tty", args: []string{"update"}, quiet: true, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
		{name: "no log disables renderer", args: []string{"update"}, stderrTTY: true, term: "xterm-256color"},
		{name: "only update animates", args: []string{"sync"}, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := updateRendererEnabled(test.args, test.quiet, test.plain, test.logAvailable, test.stderrTTY, test.term); got != test.want {
				t.Fatalf("updateRendererEnabled() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestRenderUpdateProgressShowsAllConcurrentDownloadsWithAlignedBars(t *testing.T) {
	now := time.Now()
	snapshot := updateProgressSnapshot{
		StartedAt: time.Now().Add(-time.Minute), Device: "iPod Classic", Stage: "Acquiring media",
		ActiveDownloads: []progressTask{
			{Label: "News: Morning report", StartedAt: now.Add(-20 * time.Second), LastSampleAt: now, Bytes: 5 << 20, TotalBytes: 15 << 20, BytesPerSecond: 1 << 20},
			{Label: "Science: Deep ocean", StartedAt: now.Add(-17 * time.Second), LastSampleAt: now, Bytes: 10 << 20, TotalBytes: 25 << 20, BytesPerSecond: 2 << 20},
			{Label: "History: The archive", StartedAt: now.Add(-13 * time.Second), LastSampleAt: now, Bytes: 18 << 20, TotalBytes: 30 << 20, BytesPerSecond: 3 << 20},
			{Label: "Technology: Weekly review", StartedAt: time.Now().Add(-8 * time.Second), Bytes: 8 << 20},
		},
	}
	bar := progress.New(progress.WithFillCharacters('━', '─'))
	got := renderUpdateProgress(snapshot, 120, 24, "⠋", bar, false, true)
	lines := strings.Split(got, "\n")
	if len(lines) > 24 {
		t.Fatalf("rendered %d lines for 24-row terminal:\n%s", len(lines), got)
	}
	for _, line := range lines {
		if width := lipgloss.Width(line); width > 120 {
			t.Errorf("line is %d columns in a 120-column terminal: %q", width, line)
		}
	}
	barColumns := -1
	for index, title := range []string{"News: Morning report", "Science: Deep ocean", "History: The archive", "Technology: Weekly review"} {
		var taskLine string
		for _, line := range lines {
			if strings.Contains(line, title) {
				taskLine = line
				break
			}
		}
		if taskLine == "" {
			t.Fatalf("active download %q is missing:\n%s", title, got)
		}
		if index < 3 && !strings.Contains(taskLine, "%") {
			t.Errorf("download row omits percentage: %q", taskLine)
		}
		column := strings.Index(taskLine, "━")
		if index < 3 {
			if barColumns < 0 {
				barColumns = column
			} else if column != barColumns {
				t.Errorf("progress bars start at columns %d and %d:\n%s", barColumns, column, got)
			}
		} else if strings.Contains(taskLine, "%") {
			t.Errorf("unknown download total received a fabricated percentage: %q", taskLine)
		}
	}
	if !strings.Contains(got, "33%") || !strings.Contains(got, "rx") || !strings.Contains(got, "MiB/s") {
		t.Fatalf("progress row omitted percentage, unknown-total bytes, or measured throughput:\n%s", got)
	}
	for _, line := range lines {
		if strings.Contains(line, "News: Morning report") || strings.Contains(line, "Science: Deep ocean") || strings.Contains(line, "History: The archive") || strings.Contains(line, "Technology: Weekly review") {
			if lipgloss.Width(line) > 120 {
				t.Errorf("long task row exceeds terminal width: %q", line)
			}
		}
	}
	advanced := snapshot
	advanced.ActiveDownloads = append([]progressTask(nil), snapshot.ActiveDownloads...)
	advanced.ActiveDownloads[0].Bytes = 10 << 20
	advanced.ActiveDownloads[0].TotalBytes = 15 << 20
	advancedView := renderUpdateProgress(advanced, 120, 24, "⠋", progress.New(), false, true)
	for _, line := range strings.Split(advancedView, "\n") {
		if strings.Contains(line, "News: Morning report") && strings.Index(line, "━") != barColumns {
			t.Fatalf("bar moved after the counter changed from 5 MiB to 10 MiB:\n%s", advancedView)
		}
	}
	if strings.Contains(got, "50.0%") {
		t.Errorf("percentage should use compact whole percentages: %s", got)
	}

	narrower := renderUpdateProgress(snapshot, 80, 24, "⠋", progress.New(), false, true)
	if !strings.Contains(narrower, "MiB/s") {
		t.Errorf("80-column layout omitted measured per-download throughput:\n%s", narrower)
	}
	if os.Getenv("PODSYNC_TUI_PREVIEW") != "" {
		t.Logf("120-column preview:\n%s\n80-column preview:\n%s", got, narrower)
	}
	barColumns = -1
	for index, title := range []string{"News: Morning report", "Science: Deep ocean", "History: The archive", "Technology: Weekly review"} {
		var taskLine string
		for _, line := range strings.Split(narrower, "\n") {
			if strings.Contains(line, title) {
				taskLine = line
				if width := lipgloss.Width(line); width > 80 {
					t.Errorf("80-column task row is %d cells: %q", width, line)
				}
				break
			}
		}
		if taskLine == "" {
			t.Fatalf("80-column layout hid active download %q:\n%s", title, narrower)
		}
		column := strings.Index(taskLine, "━")
		if index < 3 {
			if barColumns < 0 {
				barColumns = column
			} else if column != barColumns {
				t.Errorf("80-column progress bars are not aligned: %d != %d\n%s", column, barColumns, narrower)
			}
		}
	}
}

func TestRenderUpdateProgressShowsAllFourActiveFeeds(t *testing.T) {
	now := time.Now()
	snapshot := updateProgressSnapshot{
		StartedAt: now.Add(-time.Minute), Stage: "Refreshing feeds", FeedTotal: 8,
		FeedsCompleted: 4, FeedFetchStartedAt: now.Add(-20 * time.Second),
		ActiveFeeds: []progressTask{
			{Label: "Morning news", StartedAt: now.Add(-8 * time.Second)},
			{Label: "Science weekly", StartedAt: now.Add(-6 * time.Second)},
			{Label: "History archive", StartedAt: now.Add(-4 * time.Second)},
			{Label: "Technology review", StartedAt: now.Add(-2 * time.Second)},
		},
	}
	view := renderUpdateProgress(snapshot, 80, 24, "⠋", progress.New(), false, true)
	for _, feed := range []string{"Morning news", "Science weekly", "History archive", "Technology review"} {
		if !strings.Contains(view, feed) {
			t.Errorf("active feed %q is missing:\n%s", feed, view)
		}
	}
	for _, line := range strings.Split(view, "\n") {
		if width := lipgloss.Width(line); width > 80 {
			t.Errorf("line is %d cells in an 80-column terminal: %q", width, line)
		}
	}
}

func TestRenderUpdateProgressDoesNotInferApplicationBeforeStart(t *testing.T) {
	snapshot := updateProgressSnapshot{FeedTotal: 2, FeedsCompleted: 2, FeedFetchStartedAt: time.Now().Add(-time.Second)}
	view := renderUpdateProgress(snapshot, 100, 24, "*", progress.New(), false, true)
	if strings.Contains(view, "Apply     fetched results") {
		t.Fatalf("rendered application phase without an apply-start event:\n%s", view)
	}
	snapshot.FeedApplyStarted = true
	view = renderUpdateProgress(snapshot, 100, 24, "*", progress.New(), false, true)
	if !strings.Contains(view, "Apply     fetched results") {
		t.Fatalf("omitted application phase after apply-start event:\n%s", view)
	}
}

func TestRenderUpdateProgressKeepsAcquisitionSlotsWhenWorkersAreReplaced(t *testing.T) {
	makeTask := func(id, label string, slot int) progressTask {
		return progressTask{ID: id, Label: label, Slot: slot, StartedAt: time.Now(), Bytes: 5, TotalBytes: 15}
	}
	first := updateProgressSnapshot{
		DeviceReady: true, DeviceConfigReady: true, PlaybackReady: true,
		Stage: "Acquiring media", AcquisitionSlotCount: 4,
		ActiveDownloads: []progressTask{
			makeTask("one", "Episode one", 0), makeTask("two", "Episode two", 1),
			makeTask("three", "Episode three", 2), makeTask("four", "Episode four", 3),
		},
	}
	second := first
	second.ActiveDownloads = []progressTask{
		makeTask("one", "Episode one", 0), makeTask("five", "Episode five", 1),
		makeTask("three", "Episode three", 2), makeTask("four", "Episode four", 3),
	}
	firstView := strings.Split(renderUpdateProgress(first, 120, 24, "⠋", progress.New(), false, true), "\n")
	secondView := strings.Split(renderUpdateProgress(second, 120, 24, "⠋", progress.New(), false, true), "\n")
	lineIndex := func(lines []string, label string) int {
		for index, line := range lines {
			if strings.Contains(line, label) {
				return index
			}
		}
		return -1
	}
	for _, label := range []string{"Episode one", "Episode three", "Episode four"} {
		if before, after := lineIndex(firstView, label), lineIndex(secondView, label); before < 0 || after != before {
			t.Errorf("surviving task %q moved from row %d to %d\nfirst:\n%s\nsecond:\n%s", label, before, after, strings.Join(firstView, "\n"), strings.Join(secondView, "\n"))
		}
	}
	if got := lineIndex(secondView, "Episode five"); got != lineIndex(firstView, "Episode two") {
		t.Fatalf("replacement task moved to row %d instead of reusing row %d", got, lineIndex(firstView, "Episode two"))
	}
}

func TestRenderUpdateProgressReplacesCompletedComparisonWithActiveAcquisition(t *testing.T) {
	snapshot := updateProgressSnapshot{
		Device: "iPod", Stage: "Preparing media", Selected: 1195, Compared: 1195,
		ComparisonTotal: 1195, ComparisonComplete: true,
		Plan:            applicationdevice.PreparationSummary{OnDevice: 1042, RepairExisting: 3, CacheCandidates: 87, DownloadsNeeded: 66},
		ActiveDownloads: []progressTask{{ID: "episode-1", Label: "News: Current episode", StartedAt: time.Now(), Bytes: 5, TotalBytes: 15}},
	}
	view := renderUpdateProgress(snapshot, 80, 24, "⠋", progress.New(), false, true)
	if strings.Contains(view, "Preflight") || strings.Contains(view, "Candidates") || !strings.Contains(view, "Current episode") {
		t.Fatalf("completed planning details remained in the live region or current acquisition is missing:\n%s", view)
	}
}

func TestRenderUpdateProgressCompactsByKeepingWarningsAndActiveTasks(t *testing.T) {
	snapshot := updateProgressSnapshot{
		StartedAt: time.Now(), Device: "iPod", Stage: "Downloading media", Warnings: 1,
		DeviceReady: true, DeviceConfigReady: true, PlaybackReady: true,
		WarningExamples:   []string{"News: temporary HTTP 503"},
		NetworkDownloaded: 1,
		ActiveDownloads: []progressTask{
			{Label: "News: A long morning report title", StartedAt: time.Now(), Bytes: 5, TotalBytes: 15},
			{Label: "Science: Ocean", StartedAt: time.Now(), Bytes: 5, TotalBytes: 15},
			{Label: "History: Archive", StartedAt: time.Now(), Bytes: 5, TotalBytes: 15},
			{Label: "Technology: Weekly", StartedAt: time.Now(), Bytes: 5, TotalBytes: 15},
		},
		ActiveProcessing: []progressTask{{Label: "News: current conversion", Operation: "FFmpeg MP3 encoding", StartedAt: time.Now()}},
	}
	got := renderUpdateProgress(snapshot, 50, 8, ">", progress.New(), false, false)
	lines := strings.Split(got, "\n")
	if len(lines) > 8 {
		t.Fatalf("rendered %d lines for 8-row terminal:\n%s", len(lines), got)
	}
	for _, line := range lines {
		if width := lipgloss.Width(line); width > 50 {
			t.Errorf("line is %d columns in a 50-column terminal: %q", width, line)
		}
	}
	for _, want := range []string{"News:", "Science", "History", "Technol", "HTTP 503", "MP3"} {
		if !strings.Contains(got, want) {
			t.Errorf("short layout hid active work or warning detail %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "#") || !strings.Contains(got, "%") || strings.Contains(got, "━") || strings.Contains(got, "…") {
		t.Fatalf("ASCII fallback lost its bar/percentage or emitted Unicode glyphs:\n%s", got)
	}
	short := renderUpdateProgress(snapshot, 50, 6, ">", progress.New(), false, false)
	if !strings.Contains(short, "HTTP 503") || !strings.Contains(short, "+3") || !strings.Contains(short, "MP3") {
		t.Fatalf("very short layout failed to prioritize errors, current processing, and hidden task count:\n%s", short)
	}
}

func TestUpdateProgressModelTracksTerminalResize(t *testing.T) {
	state := newUpdateProgress(time.Now(), "/logs/update.log")
	model := updateProgressModel{
		progress: state, spinner: spinner.New(), bar: progress.New(),
		width: 80, height: 24,
	}
	updated, _ := model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	resized := updated.(updateProgressModel)
	if resized.width != 120 || resized.height != 30 {
		t.Fatalf("renderer size = %dx%d, want 120x30", resized.width, resized.height)
	}
	snapshot := state.Snapshot()
	if snapshot.TerminalWidth != 120 || snapshot.TerminalHeight != 30 {
		t.Fatalf("progress size = %dx%d, want 120x30", snapshot.TerminalWidth, snapshot.TerminalHeight)
	}
}

func TestRenderFinalUpdateSummaryRetainsDetailedCountsAndFullLogPath(t *testing.T) {
	logPath := "/home/a-user/.local/state/podsync/logs/2026-12-12_080000_update_abcd1234.log"
	snapshot := updateProgressSnapshot{
		Device: "iPod Classic", Outcome: "Update completed with warnings", Duration: 4*time.Minute + 32*time.Second,
		LogPath: logPath, TerminalWidth: 180, FeedTotal: 48, FeedsSucceeded: 47, FeedFailures: 1,
		Selected: 1195, Compared: 1195, ComparisonTotal: 1195, ComparisonComplete: true,
		Plan:          applicationdevice.PreparationSummary{OnDevice: 1042, CacheCandidates: 87, DownloadsNeeded: 66},
		ReadyOnDevice: 1042, ReadyRepaired: 2, ReadyCache: 40, ReadyNetwork: 109,
		CacheRetrieved: 40, NetworkDownloaded: 64, SharedMediaReuse: 3,
		ProcessingEpisodesComplete: 12, ProcessingOperationsDone: 15, ProcessingOperationsFailed: 1,
		CopiesCompleted: 151, PlaylistsWritten: 12, PlaylistsTotal: 12,
		DeletesCompleted: 3, DeletesTotal: 3, VerifiedFiles: 1260, VerificationTotal: 1260,
		TagCacheState: "requested", Warnings: 2, WarningExamples: []string{"News: HTTP 503", "Deep ocean: extraction failed"},
	}
	got := renderFinalUpdateSummary(snapshot, true)
	for _, want := range []string{
		"47 refreshed · 1 failed", "1,195 selected · 1,195 compared",
		"12 episodes · 15 operations · 1 operation failed", "network or shared media 109 episodes",
		"shared media reused for 3 episodes", "151", "12/12 written", "3/3", "1,260/1,260",
		"Diagnostic log", logPath, "News: HTTP 503", "Deep ocean: extraction failed",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("final summary omitted %q:\n%s", want, got)
		}
	}
}

func TestRenderFinalUpdateSummaryUsesSingularUnitsAndClearMediaLabels(t *testing.T) {
	snapshot := updateProgressSnapshot{
		Outcome: "Update complete", Duration: time.Second, TerminalWidth: 180,
		Selected: 2, Compared: 2, ComparisonTotal: 2,
		ReadyOnDevice: 1, ReadyNetwork: 1, NetworkDownloaded: 1, SharedMediaReuse: 1,
		ProcessingEpisodesComplete: 1, ProcessingOperationsDone: 1, ProcessingOperationsFailed: 1,
	}
	got := renderFinalUpdateSummary(snapshot, true)
	for _, want := range []string{
		"2 episodes total", "device 1 episode", "cache 0 episodes", "network or shared media 1 episode",
		"downloaded 1 episode", "shared media reused for 1 episode",
		"1 episode · 1 operation · 1 operation failed",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("final summary omitted %q:\n%s", want, got)
		}
	}
}

func TestRenderFinalUpdateSummaryShowsNoDownloadAndCompletedWork(t *testing.T) {
	snapshot := updateProgressSnapshot{
		Device: "iPod mini", Outcome: "Update complete", Duration: 19 * time.Second,
		LogPath: "/home/user/.local/state/podsync/logs/update.log", TerminalWidth: 80,
		FeedTotal: 48, FeedsSucceeded: 48, Selected: 840, Compared: 840,
		ComparisonComplete: true, VerificationComplete: true,
	}
	got := renderFinalUpdateSummary(snapshot, true)
	for _, want := range []string{"iPod mini", "48 refreshed · 0 failed", "840 selected · 840 compared", "Media retrieval", "none required", "Transferred files", "Verified files", "0/0", "19s", "Diagnostic log"} {
		if !strings.Contains(got, want) {
			t.Errorf("no-download summary omitted %q:\n%s", want, got)
		}
	}
}

func TestUpdateProgressColorsUseTerminalPaletteWithoutSettingBackground(t *testing.T) {
	oldWriter := lipgloss.Writer
	writer := colorprofile.NewWriter(io.Discard, []string{"TERM=xterm-256color"})
	writer.Profile = colorprofile.ANSI
	lipgloss.Writer = writer
	defer func() { lipgloss.Writer = oldWriter }()

	snapshot := updateProgressSnapshot{
		Device: "iPod", Stage: "Transferring files",
		ActiveDownloads: []progressTask{{Label: "News: Example", StartedAt: time.Now(), Bytes: 3, TotalBytes: 5}},
	}
	view := renderUpdateProgress(snapshot, 80, 24, "⠋", progress.New(), true, true)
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
	outputReader := readPTYOutput(master)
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
	printPlainUpdateSummary(progressState.Snapshot())
	if _, err := io.WriteString(slave, "after-progress\n"); err != nil {
		t.Fatalf("write after renderer exit: %v", err)
	}
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	output := collectPTYOutput(t, outputReader)
	text := string(output)
	if !strings.Contains(text, "podsync") || !strings.Contains(text, "Diagnostic log") || !strings.Contains(text, "after-progress") {
		t.Fatalf("inline final view/scrollback marker missing from PTY output: %q", text)
	}
	if strings.Contains(text, "\x1b[?1049h") || strings.Contains(text, "\x1b[?1049l") {
		t.Fatalf("renderer used the alternate screen buffer: %q", text)
	}
	if regexp.MustCompile(`\x1b\[[0-9;]*m`).MatchString(text) {
		t.Fatalf("NO_COLOR output contains ANSI styling: %q", text)
	}
}

func TestInteractiveUpdateShowsLiveFeedAndFinalNoDownloadSummary(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, `<rss version="2.0"><channel><title>News</title><link>https://example.com</link><description>News</description></channel></rss>`)
	}))
	defer server.Close()
	deviceRoot := t.TempDir()
	deviceConfig := filepath.Join(t.TempDir(), "device.toml")
	writeDeviceConfigFixture(t, deviceConfig, curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: server.URL + "/news.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst}},
	})
	installDeviceConfigForTest(t, deviceRoot, deviceConfig)

	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	outputReader := readPTYOutput(master)
	previousStderr := os.Stderr
	os.Stderr = slave
	defer func() { os.Stderr = previousStderr }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")

	invocation, err := logging.OpenInvocationLog(logging.InvocationOptions{
		Directory: filepath.Join(t.TempDir(), "logs"), Command: "update", Version: "test",
		DeviceRoots: []string{deviceRoot}, Console: slave, Mode: logging.OutputFileOnly, StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	restoreRuntime := setCommandRuntime(invocation.Logger(), slave, false, invocation, true)
	ctx := withHTTPClient(withHostConfig(context.Background(), hostconfig.Default()), server.Client())
	started := time.Now()
	updateErr := update(ctx, []string{"--device-root", deviceRoot})
	finishErr := invocation.Finish("success", time.Since(started))
	restoreRuntime()
	if updateErr != nil {
		t.Fatalf("interactive update returned error: %v", updateErr)
	}
	if finishErr != nil {
		t.Fatalf("finish invocation log: %v", finishErr)
	}
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	output := collectPTYOutput(t, outputReader)
	text := string(output)
	if os.Getenv("PODSYNC_TUI_PREVIEW") != "" {
		t.Logf("synthetic 80-column interactive update:\n%s", strings.ReplaceAll(ansi.Strip(text), "\r", ""))
	}
	for _, want := range []string{"news", "Device and configuration", "Refresh podcast feeds", "Compare selected episodes", "Media retrieval", "none required", "Diagnostic log"} {
		if !strings.Contains(text, want) {
			t.Errorf("interactive no-download update omitted %q:\n%s", want, text)
		}
	}
	if count := strings.Count(ansi.Strip(text), "Refresh podcast feeds"); count != 1 {
		t.Fatalf("refresh result appeared %d times in scrollback, want one: %q", count, ansi.Strip(text))
	}
	if strings.Contains(text, "\x1b[?1049h") || strings.Contains(text, "\x1b[?1049l") {
		t.Fatalf("interactive update used the alternate screen: %q", text)
	}
}
