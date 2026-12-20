package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	syncpkg "sync"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/lipgloss/v2"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/charmbracelet/colorprofile"
	"github.com/creack/pty"
)

func TestRenderFinalUpdateSummaryPreservesTrustedANSIAndSanitizesExternalText(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer slave.Close()
	defer master.Close()
	previousStderr := os.Stderr
	os.Stderr = slave
	defer func() { os.Stderr = previousStderr }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	oldWriter := lipgloss.Writer
	writer := colorprofile.NewWriter(slave, os.Environ())
	writer.Profile = colorprofile.ANSI
	lipgloss.Writer = writer
	defer func() { lipgloss.Writer = oldWriter }()

	snapshot := updateProgressSnapshot{
		Device: "HANSPOD\x1b[2J 日本語", Outcome: "Update complete", Duration: time.Second,
		FinalError:      "publisher error\x1b[31m https://example.test/feed?token=secret",
		WarningExamples: []string{"Episode: 日本語\x1b[2J https://example.test/audio?key=secret"},
		LogPath:         "/tmp/podsync\x1b[2J.log", TerminalWidth: 120,
	}

	rendered := renderFinalUpdateSummary(snapshot, true)
	if !strings.Contains(rendered, "\x1b[") {
		t.Fatalf("trusted status styling was not retained: %q", rendered)
	}
	if strings.Contains(rendered, `\u001b[1;32m`) || strings.Contains(rendered, "secret") {
		t.Fatalf("summary contains escaped trusted styling or unredacted external data: %q", rendered)
	}
	if !strings.Contains(rendered, `\u001b[2J`) || !strings.Contains(rendered, "日本語") {
		t.Fatalf("external control text or Unicode was not safely preserved: %q", rendered)
	}
}

func TestRenderFinalUpdateSummaryASCIIAndNonInteractiveModes(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	snapshot := updateProgressSnapshot{Outcome: "Update complete", Duration: time.Second, TerminalWidth: 120}
	ascii := renderFinalUpdateSummary(snapshot, false)
	if strings.ContainsAny(ascii, "✓⚠✗·━─…") || !strings.Contains(ascii, "+ Update complete") || strings.Contains(ascii, "\x1b[") {
		t.Fatalf("ASCII summary contains Unicode glyphs or styling: %q", ascii)
	}

	t.Setenv("TERM", "dumb")
	var output strings.Builder
	restore := setCommandRuntime(nil, &output, false, nil, false)
	printProgressSummary(snapshot)
	restore()
	if output.Len() == 0 || strings.Contains(output.String(), "\x1b[") {
		t.Fatalf("non-interactive summary output = %q", output.String())
	}
}

func TestUpdateRendererShutdownThenColoredSummaryKeepsTrustedANSI(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 120}); err != nil {
		t.Fatal(err)
	}
	outputReader := readPTYOutput(master)
	previousStderr := os.Stderr
	os.Stderr = slave
	defer func() { os.Stderr = previousStderr }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	t.Setenv("LANG", "en_US.UTF-8")

	state := newUpdateProgress(time.Now(), "/tmp/update.log")
	renderer, err := startUpdateRenderer(state)
	if err != nil {
		t.Fatal(err)
	}
	state.Finish(nil)
	if err := renderer.Wait(); err != nil {
		t.Fatal(err)
	}
	restore := setCommandRuntime(nil, slave, false, nil, false)
	printProgressSummary(state.Snapshot())
	restore()
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	output := collectPTYOutput(t, outputReader)
	text := string(output)
	if !regexp.MustCompile(`\x1b\[[0-9;]*m`).MatchString(text) {
		t.Fatalf("styled final summary after renderer shutdown has no ANSI styling: %q", text)
	}
	if strings.Contains(text, `\u001b[1;32m`) {
		t.Fatalf("trusted ANSI was escaped after renderer shutdown: %q", text)
	}
}

func TestLiveFileLabelsSanitizeTerminalControls(t *testing.T) {
	state := newUpdateProgress(time.Now(), "")
	const relative = "Podcasts/a\nb\tc-日本語\x1b[2J.mp3"
	state.HandleFile(applicationdevice.FileProgress{
		Phase: "copy", Started: true, Relative: relative,
	})
	view := renderUpdateProgress(state.Snapshot(), 120, 24, ">", progress.New(), false, true)
	if strings.Contains(view, "\x1b[2J") || strings.ContainsRune(view, '\t') || strings.Contains(view, "Podcasts/a\nb") {
		t.Fatalf("live filename contains raw terminal control or line break: %q", view)
	}
	if !strings.Contains(view, `a\nb\tc-日本語\u001b[2J.mp3`) {
		t.Fatalf("live filename was not safely rendered with Unicode preserved: %q", view)
	}
	if state.Snapshot().CurrentCopy != `Podcasts/a\nb\tc-日本語\u001b[2J.mp3` {
		t.Fatalf("sanitized internal copy path was not retained: %q", state.Snapshot().CurrentCopy)
	}
}

type blockedUpdateRendererOutput struct {
	started     chan struct{}
	release     chan struct{}
	startedOnce syncpkg.Once
	releaseOnce syncpkg.Once
	mu          syncpkg.Mutex
	writes      int
	captured    bytes.Buffer
}

func newBlockedUpdateRendererOutput() *blockedUpdateRendererOutput {
	return &blockedUpdateRendererOutput{started: make(chan struct{}), release: make(chan struct{})}
}

func (output *blockedUpdateRendererOutput) Write(value []byte) (int, error) {
	output.mu.Lock()
	output.writes++
	output.mu.Unlock()
	output.startedOnce.Do(func() { close(output.started) })
	<-output.release
	output.mu.Lock()
	_, _ = output.captured.Write(value)
	output.mu.Unlock()
	return len(value), nil
}

func (output *blockedUpdateRendererOutput) writeCount() int {
	output.mu.Lock()
	defer output.mu.Unlock()
	return output.writes
}

func (output *blockedUpdateRendererOutput) text() string {
	output.mu.Lock()
	defer output.mu.Unlock()
	return output.captured.String()
}

func (output *blockedUpdateRendererOutput) unblock() {
	output.releaseOnce.Do(func() { close(output.release) })
}

func TestUpdateRendererShutdownIsBoundedForBlockedOutput(t *testing.T) {
	for _, stopMethod := range []string{"wait", "kill"} {
		t.Run(stopMethod, func(t *testing.T) {
			output := newBlockedUpdateRendererOutput()
			state := newUpdateProgress(time.Now(), "")
			previousWriter := lipgloss.Writer
			renderer, err := startUpdateRendererWithOutput(state, output)
			if err != nil {
				t.Fatal(err)
			}
			renderer.shutdownTimeout = 40 * time.Millisecond
			t.Cleanup(func() {
				output.unblock()
				select {
				case <-renderer.Done():
				case <-time.After(time.Second):
					t.Error("renderer did not finish after blocked output was released")
				}
			})
			select {
			case <-output.started:
			case <-time.After(time.Second):
				t.Fatal("renderer did not attempt output")
			}

			started := time.Now()
			if stopMethod == "wait" {
				if err := renderer.Wait(); err == nil {
					t.Fatal("Wait succeeded despite blocked output")
				}
			} else {
				renderer.Kill()
			}
			if elapsed := time.Since(started); elapsed > time.Second {
				t.Fatalf("%s blocked for %s after output stalled", stopMethod, elapsed)
			}
			if lipgloss.Writer == previousWriter {
				t.Fatal("Lip Gloss color writer was restored before the renderer stopped")
			}
			select {
			case <-renderer.Done():
				t.Fatal("renderer unexpectedly completed while output remained blocked")
			default:
			}
			if got := output.writeCount(); got != 1 {
				t.Fatalf("underlying writes before release = %d, want the single blocked write", got)
			}
			output.unblock()
			select {
			case <-renderer.Done():
			case <-time.After(time.Second):
				t.Fatal("renderer did not finish after output was released")
			}
			if lipgloss.Writer != previousWriter {
				t.Fatal("Lip Gloss color writer was not restored after renderer stopped")
			}
			if got := output.writeCount(); got != 1 {
				t.Fatalf("underlying writes after shutdown = %d, want no new renderer writes", got)
			}
		})
	}
}

func TestUpdateWithRendererSkipsSummaryWhileRendererOutputIsBlocked(t *testing.T) {
	output := newBlockedUpdateRendererOutput()
	invocation, err := logging.OpenInvocationLog(logging.InvocationOptions{
		Directory: filepath.Join(t.TempDir(), "logs"),
		Command:   "update",
		Console:   output,
		Mode:      logging.OutputFileOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	state := newUpdateProgress(time.Now(), invocation.Path())
	restoreRuntime := setCommandRuntime(invocation.Logger(), output, false, invocation, true)
	t.Cleanup(restoreRuntime)

	renderer, err := startUpdateRendererWithOutput(state, output)
	if err != nil {
		_ = invocation.Finish("failure", time.Second)
		t.Fatal(err)
	}
	renderer.shutdownTimeout = 40 * time.Millisecond
	t.Cleanup(func() {
		output.unblock()
		select {
		case <-renderer.Done():
		case <-time.After(time.Second):
			t.Error("renderer did not finish after output was released")
		}
		_ = invocation.Finish("failure", time.Second)
	})
	select {
	case <-output.started:
	case <-time.After(time.Second):
		t.Fatal("renderer did not attempt output")
	}

	deviceRoot := filepath.Join(t.TempDir(), "missing-device")
	updateErr := runWithRenderer(context.Background(), state, renderer, invocation, invocation.FileFailure(), func(ctx context.Context) error {
		return runUpdate(ctx, updateOptions{deviceRoot: deviceRoot})
	})
	if updateErr == nil {
		t.Fatal("update succeeded with a missing device root")
	}
	if commandPresentationSafe() {
		t.Fatal("presentation was marked safe while the renderer write remained blocked")
	}
	if got := output.writeCount(); got != 1 {
		t.Fatalf("underlying writes before release = %d, want only the blocked renderer frame", got)
	}

	output.unblock()
	select {
	case <-renderer.Done():
	case <-time.After(time.Second):
		t.Fatal("renderer did not stop after output was released")
	}
	if got := output.writeCount(); got != 1 {
		t.Fatalf("underlying writes after renderer shutdown = %d, want no final-summary or live writes", got)
	}
}

func TestUpdateWithRendererMirrorsDiagnosticsWhenOutputUnblocksAfterLogFailure(t *testing.T) {
	output := newBlockedUpdateRendererOutput()
	invocation, err := logging.OpenInvocationLog(logging.InvocationOptions{
		Directory: filepath.Join(t.TempDir(), "logs"),
		Command:   "update",
		Console:   output,
		Mode:      logging.OutputFileOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	state := newUpdateProgress(time.Now(), invocation.Path())
	restoreRuntime := setCommandRuntime(invocation.Logger(), output, false, invocation, true)
	t.Cleanup(restoreRuntime)
	renderer, err := startUpdateRendererWithOutput(state, output)
	if err != nil {
		_ = invocation.Finish("failure", time.Second)
		t.Fatal(err)
	}
	renderer.shutdownTimeout = 40 * time.Millisecond
	// This is the signal emitted by InvocationLog.FileFailure after a sink error.
	fileFailure := make(chan struct{})
	syncStarted := make(chan struct{})
	syncRelease := make(chan struct{})
	var syncReleaseOnce syncpkg.Once
	releaseSync := func() { syncReleaseOnce.Do(func() { close(syncRelease) }) }
	runDone := make(chan error, 1)
	finished := false
	t.Cleanup(func() {
		output.unblock()
		releaseSync()
		select {
		case <-renderer.Done():
		case <-time.After(time.Second):
			t.Error("renderer did not finish after output was released")
		}
		if !finished {
			_ = invocation.Finish("failure", time.Second)
		}
	})
	select {
	case <-output.started:
	case <-time.After(time.Second):
		t.Fatal("renderer did not attempt output")
	}
	go func() {
		runDone <- runWithRenderer(context.Background(), state, renderer, invocation, fileFailure, func(context.Context) error {
			close(syncStarted)
			<-syncRelease
			return errors.New("synthetic sync failure")
		})
	}()
	select {
	case <-syncStarted:
	case <-time.After(time.Second):
		t.Fatal("sync did not start")
	}
	close(fileFailure)
	deadline := time.Now().Add(time.Second)
	for commandPresentationSafe() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if commandPresentationSafe() {
		t.Fatal("file failure did not enter the blocked-output fallback path")
	}
	if invocation.OutputMode() != logging.OutputFileOnly {
		t.Fatalf("output mode while renderer is blocked = %v, want file-only", invocation.OutputMode())
	}

	output.unblock()
	select {
	case <-renderer.Done():
	case <-time.After(time.Second):
		t.Fatal("renderer did not stop after output recovered")
	}
	select {
	case err := <-runDone:
		t.Fatalf("update returned before the blocked sync completed: %v", err)
	default:
	}
	releaseSync()
	if err := <-runDone; err == nil {
		t.Fatal("update succeeded despite the synthetic sync failure")
	}
	if invocation.OutputMode() != logging.OutputMirror || !commandPresentationSafe() {
		t.Fatalf("late fallback mode/safety = %v/%v, want mirror/safe", invocation.OutputMode(), commandPresentationSafe())
	}
	commandLogger("cli").Error("Command failed: synthetic sync failure")
	if err := invocation.Finish("failure", time.Second); err != nil {
		t.Fatal(err)
	}
	finished = true

	for _, want := range []string{
		"Persistent invocation log failed; continuing with append-only stderr diagnostics",
		"Update failed",
		"Command failed: synthetic sync failure",
		"Command outcome: failure",
	} {
		if !strings.Contains(output.text(), want) {
			t.Errorf("stderr fallback output omits %q: %s", want, output.text())
		}
	}
	if got := strings.Count(output.text(), "Persistent invocation log failed; continuing with append-only stderr diagnostics"); got != 1 {
		t.Fatalf("fallback warnings written to stderr = %d, want one", got)
	}
}

func TestUpdateWithRendererRunDoneFirstMirrorsAfterFailureArrivesDuringWait(t *testing.T) {
	output := newBlockedUpdateRendererOutput()
	invocation, err := logging.OpenInvocationLog(logging.InvocationOptions{
		Directory: filepath.Join(t.TempDir(), "logs"),
		Command:   "update",
		Console:   output,
		Mode:      logging.OutputFileOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	state := newUpdateProgress(time.Now(), invocation.Path())
	restoreRuntime := setCommandRuntime(invocation.Logger(), output, false, invocation, true)
	t.Cleanup(restoreRuntime)
	renderer, err := startUpdateRendererWithOutput(state, output)
	if err != nil {
		_ = invocation.Finish("failure", time.Second)
		t.Fatal(err)
	}
	renderer.shutdownTimeout = time.Second
	fileFailure := make(chan struct{})
	finished := false
	t.Cleanup(func() {
		output.unblock()
		select {
		case <-renderer.Done():
		case <-time.After(time.Second):
			t.Error("renderer did not finish after output was released")
		}
		if !finished {
			_ = invocation.Finish("failure", time.Second)
		}
	})
	select {
	case <-output.started:
	case <-time.After(time.Second):
		t.Fatal("renderer did not attempt output")
	}

	runDone := make(chan error, 1)
	go func() {
		runDone <- runWithRenderer(context.Background(), state, renderer, invocation, fileFailure, func(context.Context) error {
			return errors.New("synthetic sync failure")
		})
	}()
	deadline := time.Now().Add(time.Second)
	for !state.Snapshot().Finished && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !state.Snapshot().Finished {
		t.Fatal("runDone branch did not finish progress before renderer wait")
	}
	close(fileFailure)
	output.unblock()
	if err := <-runDone; err == nil {
		t.Fatal("update succeeded despite the synthetic sync failure")
	}
	select {
	case <-renderer.Done():
	case <-time.After(time.Second):
		t.Fatal("renderer did not stop after output recovered")
	}
	if invocation.OutputMode() != logging.OutputMirror || !commandPresentationSafe() {
		t.Fatalf("runDone fallback mode/safety = %v/%v, want mirror/safe", invocation.OutputMode(), commandPresentationSafe())
	}
	commandLogger("cli").Error("Command failed: synthetic sync failure")
	if err := invocation.Finish("failure", time.Second); err != nil {
		t.Fatal(err)
	}
	finished = true

	for _, want := range []string{
		"Persistent invocation log failed; continuing with append-only stderr diagnostics",
		"Update failed",
		"Error",
		"synthetic sync failure",
		"Command failed: synthetic sync failure",
		"Command outcome: failure",
	} {
		if !strings.Contains(output.text(), want) {
			t.Errorf("runDone-first stderr output omits %q: %s", want, output.text())
		}
	}
}
