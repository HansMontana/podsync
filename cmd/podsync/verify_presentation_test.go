package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/curation"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
)

func TestVerifyProgressKeepsCheckedAndFailedPathsDistinct(t *testing.T) {
	progress := newVerifyProgress(time.Now(), "/logs/verify.log")
	progress.HandleFile(applicationdevice.FileProgress{Phase: "verify", Total: 3})
	progress.HandleFile(applicationdevice.FileProgress{Phase: "verify", Completed: 1, Total: 3, Relative: "Podcasts/first.mp3"})
	progress.HandleFile(applicationdevice.FileProgress{Phase: "verify", Completed: 2, Total: 3, Relative: "Podcasts/second.mp3"})
	progress.HandleFile(applicationdevice.FileProgress{
		Phase: "verify", Completed: 2, Total: 3, Relative: "Podcasts/missing.mp3",
		Err: errors.New("managed file is missing"),
	})
	progress.Finish(errors.New(`verify managed file "Podcasts/missing.mp3": managed file is missing`))

	snapshot := progress.Snapshot()
	if snapshot.VerificationCompleted != 2 || snapshot.VerificationTotal != 3 || snapshot.VerificationComplete {
		t.Fatalf("failed verification progress = %d/%d complete=%v", snapshot.VerificationCompleted, snapshot.VerificationTotal, snapshot.VerificationComplete)
	}
	if snapshot.CurrentVerification != "Podcasts/second.mp3" || snapshot.VerificationFailedPath != "Podcasts/missing.mp3" {
		t.Fatalf("checked/failed paths = %q/%q", snapshot.CurrentVerification, snapshot.VerificationFailedPath)
	}
	output := renderFinalUpdateSummary(snapshot, false)
	for _, want := range []string{"Verify failed", "2/3 files checked before failure", "Last checked", "Podcasts/second.mp3", "Failed candidate", "Podcasts/missing.mp3", "file is missing", "/logs/verify.log"} {
		if !strings.Contains(output, want) {
			t.Errorf("verification summary omits %q:\n%s", want, output)
		}
	}
}

func TestVerifyProgressReportsEmptySuccessAndEarlyFailureAccurately(t *testing.T) {
	empty := newVerifyProgress(time.Now(), "")
	empty.SetVerifiedFiles(0)
	empty.Finish(nil)
	emptyOutput := renderFinalUpdateSummary(empty.Snapshot(), false)
	for _, want := range []string{"Verify complete", "no managed files"} {
		if !strings.Contains(emptyOutput, want) {
			t.Errorf("empty verification summary omits %q:\n%s", want, emptyOutput)
		}
	}

	earlyFailure := newVerifyProgress(time.Now(), "")
	earlyFailure.Finish(errors.New("load managed-files manifest"))
	failureOutput := renderFinalUpdateSummary(earlyFailure.Snapshot(), false)
	if !strings.Contains(failureOutput, "Verify failed") || !strings.Contains(failureOutput, "load managed-files manifest") {
		t.Fatalf("early failure summary lacks failure details:\n%s", failureOutput)
	}
	if strings.Contains(failureOutput, "Verified files") || strings.Contains(failureOutput, "no managed files") {
		t.Fatalf("early failure summary implies a successful count:\n%s", failureOutput)
	}

	allCheckedThenFailed := newVerifyProgress(time.Now(), "")
	allCheckedThenFailed.HandleFile(applicationdevice.FileProgress{Phase: "verify", Total: 1})
	allCheckedThenFailed.HandleFile(applicationdevice.FileProgress{Phase: "verify", Completed: 1, Total: 1, Relative: "Podcasts/checked.mp3"})
	allCheckedThenFailed.Finish(errors.New("verification operation failed after checking files"))
	allCheckedOutput := renderFinalUpdateSummary(allCheckedThenFailed.Snapshot(), false)
	if !strings.Contains(allCheckedOutput, "Verify failed") ||
		!strings.Contains(allCheckedOutput, "1/1 files checked before failure") ||
		strings.Contains(allCheckedOutput, "Verification           1/1 files checked\n") {
		t.Fatalf("N/N progress was incorrectly treated as successful completion:\n%s", allCheckedOutput)
	}
}

func TestRunCLIVerifyInteractivePlainQuietAndHelp(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	deviceRoot := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device.toml")
	writeDeviceConfigFixture(t, configPath, curation.Config{})
	installDeviceConfigForTest(t, deviceRoot, configPath)
	previousDetector := invocationPotentialDeviceRoots
	invocationPotentialDeviceRoots = func() ([]string, error) {
		return nil, errors.New("synthetic verify mount warning")
	}
	t.Cleanup(func() { invocationPotentialDeviceRoots = previousDetector })

	code, output := runCLIOnPTY(t, []string{"verify", "--device-root", deviceRoot})
	text := string(output)
	if code != 0 || !strings.Contains(text, "Final verification summary follows") || !strings.Contains(text, "Verify complete") || !strings.Contains(text, "no managed files") {
		t.Fatalf("interactive verify exit/output = %d/%q", code, output)
	}
	assertInvocationLogContains(t, logDirectory, "Verified 0 managed files")
	warningIndex := strings.Index(text, "synthetic verify mount warning")
	rendererIndex := strings.Index(text, "\x1b[?25l")
	if warningIndex < 0 || rendererIndex < 0 || warningIndex >= rendererIndex {
		t.Errorf("pre-renderer warning was not visible before renderer startup:\n%s", text)
	}
	if !strings.Contains(text, filepath.Base(deviceRoot)) {
		t.Errorf("resolved device identity %q is missing from final summary:\n%s", filepath.Base(deviceRoot), text)
	}
	for _, irrelevant := range []string{"Refreshing", "Syncing", "Media retrieval", "Transferred files", "Rockbox"} {
		if strings.Contains(text, irrelevant) {
			t.Errorf("verify output contains unrelated stage %q:\n%s", irrelevant, text)
		}
	}

	missingRoot := filepath.Join(t.TempDir(), "not-mounted")
	code, output = runCLIOnPTY(t, []string{"verify", "--device-root", missingRoot})
	if code != 1 || !strings.Contains(string(output), "Verify failed") || !strings.Contains(string(output), "Diagnostic log") {
		t.Fatalf("interactive verify failure exit/output = %d/%q", code, output)
	}

	checkedPath := "Podcasts/news/episode-042.mp3"
	writeManagedFiles(t, deviceRoot, []string{checkedPath, "Podcasts/news/missing-043.mp3"}, map[string][]byte{
		checkedPath: []byte("synthetic nonempty podcast audio"),
	})
	code, output = runCLIOnPTY(t, []string{"verify", "--device-root", deviceRoot})
	failureText := string(output)
	for _, want := range []string{"Verify failed", "1/2 files checked before failure", "Last checked", checkedPath, "Failed candidate", "missing-043.mp3"} {
		if code != 1 || !strings.Contains(failureText, want) {
			t.Errorf("partial interactive verification omitted %q (exit %d):\n%s", want, code, failureText)
		}
	}

	for _, args := range [][]string{
		{"verify", "--device-root", missingRoot, "-p"},
		{"verify", "--device-root", missingRoot, "--plain"},
		{"verify", "--device-root", missingRoot, "-p=true"},
	} {
		code, output = runCLIOnPTY(t, args)
		if code != 1 || strings.ContainsRune(string(output), '\x1b') || !strings.Contains(string(output), "Command failed") {
			t.Errorf("plain verify %v exit/output = %d/%q", args, code, output)
		}
	}
	code, output = runCLIOnPTY(t, []string{"verify", "--device-root", missingRoot, "--plain", "--quiet"})
	if code != 1 || len(output) != 0 {
		t.Fatalf("quiet verify exit/output = %d/%q", code, output)
	}

	code, stdout, stderr := runCLIWithCapturedStreams(t, []string{"verify", "--device-root", missingRoot})
	if code != 1 || stdout != "" || strings.ContainsRune(stderr, '\x1b') || !strings.Contains(stderr, "Command failed") {
		t.Fatalf("redirected verify output = %d/%q/%q", code, stdout, stderr)
	}

	entries, err := os.ReadDir(logDirectory)
	if err != nil {
		t.Fatal(err)
	}
	logCount := countLogs(entries)
	code, stdout, stderr = runCLIWithCapturedStreams(t, []string{"verify", "--help"})
	if code != 0 || !strings.Contains(stdout, "--plain") || stderr != "" {
		t.Fatalf("verify help = %d/%q/%q", code, stdout, stderr)
	}
	entries, err = os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != logCount {
		t.Fatalf("successful verify help changed invocation logs: logs=%v err=%v", entries, err)
	}
	code, stdout, stderr = runCLIWithCapturedStreams(t, []string{"verify", "--d", "--plain", "--help"})
	if code != 0 || !strings.Contains(stdout, "Usage: podsync verify") || !strings.Contains(stdout, "--plain") || stderr != "" {
		t.Fatalf("device-root value resembling an output option disrupted successful help: %d/%q/%q", code, stdout, stderr)
	}
	entries, err = os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != logCount {
		t.Fatalf("--d --plain --help created an invocation log: entries=%v err=%v", entries, err)
	}

	for _, args := range [][]string{
		{"verify", "--device-root", missingRoot, "--p", "--plain=false"},
		{"verify", "--device-root", missingRoot, "--plain", "--p=false"},
	} {
		code, output = runCLIOnPTY(t, args)
		if code != 1 || !strings.Contains(string(output), "Final verification summary follows") || !strings.Contains(string(output), "Verify failed") {
			t.Errorf("last false plain spelling did not restore interactive verify for %v: %d/%q", args, code, output)
		}
	}
}

func TestInteractiveVerifyIgnoresCallerCancellationAndPreservesNonemptyManifest(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	deviceRoot := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device.toml")
	writeDeviceConfigFixture(t, configPath, curation.Config{})
	installDeviceConfigForTest(t, deviceRoot, configPath)
	relative := "Podcasts/news/episode-042.mp3"
	writeManagedFiles(t, deviceRoot, []string{relative}, map[string][]byte{
		relative: []byte("synthetic nonempty podcast audio"),
	})
	before := readDeviceTree(t, deviceRoot)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code, output := runVerifyWithContextOnPTY(t, ctx, deviceRoot, logDirectory)
	if code != 0 {
		t.Fatalf("interactive verify failed: %d\n%s", code, output)
	}
	text := string(output)
	for _, want := range []string{"Verify complete", "1/1 files checked", relative, filepath.Base(deviceRoot)} {
		if !strings.Contains(text, want) {
			t.Errorf("interactive nonempty verification omitted %q:\n%s", want, text)
		}
	}
	assertInvocationLogContains(t, logDirectory, "Verified 1 managed files")
	after := readDeviceTree(t, deviceRoot)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("verify changed device files:\nbefore=%v\nafter=%v", before, after)
	}

	missing := "Podcasts/news/missing-043.mp3"
	writeManagedFiles(t, deviceRoot, []string{relative, missing}, map[string][]byte{
		relative: []byte("synthetic nonempty podcast audio"),
	})
	failureBefore := readDeviceTree(t, deviceRoot)
	code, output = runVerifyWithContextOnPTY(t, ctx, deviceRoot, logDirectory)
	if code != 1 || !strings.Contains(string(output), "managed file is missing") {
		t.Fatalf("interactive verify hid a real error behind caller cancellation: %d\n%s", code, output)
	}
	if afterFailure := readDeviceTree(t, deviceRoot); !reflect.DeepEqual(failureBefore, afterFailure) {
		t.Fatalf("failed interactive verify changed device files:\nbefore=%v\nafter=%v", failureBefore, afterFailure)
	}
}

func TestNoninteractiveVerifyIgnoresCallerCancellationAndChecksNonemptyManifest(t *testing.T) {
	deviceRoot := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device.toml")
	writeDeviceConfigFixture(t, configPath, curation.Config{})
	installDeviceConfigForTest(t, deviceRoot, configPath)
	relative := "Podcasts/news/episode-042.mp3"
	writeManagedFiles(t, deviceRoot, []string{relative}, map[string][]byte{
		relative: []byte("synthetic nonempty podcast audio"),
	})
	before := readDeviceTree(t, deviceRoot)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var diagnostics bytes.Buffer
	restoreRuntime := setCommandRuntime(logging.New(&diagnostics), io.Discard, false, nil, false)
	restorePlain := setCommandPlain(false)
	err := verify(ctx, []string{"--device-root", deviceRoot})
	restorePlain()
	restoreRuntime()
	if err != nil {
		t.Fatalf("verify() returned an error for canceled caller context: %v", err)
	}
	if !strings.Contains(diagnostics.String(), "Verified 1 managed files") {
		t.Fatalf("noninteractive verify did not check the nonempty manifest: %q", diagnostics.String())
	}
	after := readDeviceTree(t, deviceRoot)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("verify changed device files:\nbefore=%v\nafter=%v", before, after)
	}

	missing := "Podcasts/news/missing-043.mp3"
	writeManagedFiles(t, deviceRoot, []string{relative, missing}, map[string][]byte{
		relative: []byte("synthetic nonempty podcast audio"),
	})
	failureBefore := readDeviceTree(t, deviceRoot)
	err = verify(ctx, []string{"--device-root", deviceRoot})
	if err == nil || !strings.Contains(err.Error(), "managed file is missing") {
		t.Fatalf("noninteractive verify hid a real error behind caller cancellation: %v", err)
	}
	if afterFailure := readDeviceTree(t, deviceRoot); !reflect.DeepEqual(failureBefore, afterFailure) {
		t.Fatalf("failed noninteractive verify changed device files:\nbefore=%v\nafter=%v", failureBefore, afterFailure)
	}
}

func TestUpdateVerificationContextAfterPrecheckDependsOnProgress(t *testing.T) {
	deviceRoot := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device.toml")
	writeDeviceConfigFixture(t, configPath, curation.Config{})
	installDeviceConfigForTest(t, deviceRoot, configPath)
	before := readDeviceTree(t, deviceRoot)

	ctx, cancel := context.WithCancel(context.Background())
	if err := ctx.Err(); err != nil {
		t.Fatalf("context canceled before update's pre-verification check: %v", err)
	}
	// runUpdate checks ctx.Err() immediately before this verification boundary.
	cancel()

	verified, err := verifyUpdateDevice(ctx, deviceRoot, nil)
	if err != nil || verified != 0 {
		t.Fatalf("noninteractive update verification = %d, %v; want background-context success", verified, err)
	}
	progressState := newUpdateProgress(time.Now(), "")
	if _, err := verifyUpdateDevice(ctx, deviceRoot, progressState); !errors.Is(err, context.Canceled) {
		t.Fatalf("interactive update verification error = %v, want caller cancellation", err)
	}
	if after := readDeviceTree(t, deviceRoot); !reflect.DeepEqual(before, after) {
		t.Fatalf("update verification changed device files:\nbefore=%v\nafter=%v", before, after)
	}
}

func TestUpdateVerificationEventsKeepLiveProgressUntilOperationReturns(t *testing.T) {
	progressState := newUpdateProgress(time.Now(), "")
	progressState.SetDeviceReady("/media/verify-test-device")
	progressState.SetDeviceConfigReady()
	progressState.SetPlaybackReady()
	progressState.SetStage("Verifying device contents")
	progressState.HandleFile(applicationdevice.FileProgress{Phase: "verify", Total: 1500})
	progressState.HandleFile(applicationdevice.FileProgress{
		Phase: "verify", Completed: 1000, Total: 1500,
		Relative: "Podcasts/news/episode-042.mp3",
	})

	snapshot := progressState.Snapshot()
	view := renderUpdateProgress(snapshot, 80, 3, ">", progress.New(), false, true)
	if !strings.Contains(view, "1,000/1,500 files") || !strings.Contains(view, "episode-042.mp3") || !strings.Contains(view, "━") {
		t.Fatalf("update verification row omitted count, filename, or bar:\n%s", view)
	}
	if strings.Contains(view, "Podcasts/news") {
		t.Fatalf("live row showed the directory prefix instead of filename:\n%s", view)
	}
	if strings.Contains(view, "Device config") || len(strings.Split(view, "\n")) != 3 {
		t.Fatalf("discovery/config rows occupied the three-line verification display:\n%s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if width := ansi.StringWidth(line); width > 80 {
			t.Errorf("verification row is %d cells at width 80:\n%s", width, view)
		}
	}

	narrowSnapshot := snapshot
	narrowSnapshot.CurrentVerification = "Podcasts/news/ep-42.mp3"
	narrow := renderUpdateProgress(narrowSnapshot, 40, 3, ">", progress.New(), false, true)
	if !strings.Contains(narrow, "1,000/1,500") || !strings.Contains(narrow, "ep-42.mp3") {
		t.Fatalf("narrow verification row lost the complete count or filename:\n%s", narrow)
	}
	for _, line := range strings.Split(narrow, "\n") {
		if width := ansi.StringWidth(line); width > 40 {
			t.Errorf("narrow verification row is %d cells at width 40:\n%s", width, narrow)
		}
	}

	failed := newVerifyProgress(time.Now(), "")
	failed.SetDeviceReady("/media/verify-test-device")
	failed.HandleFile(applicationdevice.FileProgress{
		Phase: "verify", Completed: 0, Total: 2, Relative: "Podcasts/news/missing-043.mp3",
		Err: errors.New("managed file is missing"),
	})
	failedView := renderUpdateProgress(failed.Snapshot(), 80, 3, ">", progress.New(), false, true)
	if !strings.Contains(failedView, "failed") || !strings.Contains(failedView, "missing-043.mp3") {
		t.Fatalf("live verification row did not distinguish the failed candidate:\n%s", failedView)
	}
}

func writeManagedFiles(t *testing.T, root string, paths []string, contents map[string][]byte) {
	t.Helper()
	for relative, data := range contents {
		full := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := (devicefs.Layout{Root: root}).SaveCommittedManagedPaths(paths); err != nil {
		t.Fatal(err)
	}
}

func assertInvocationLogContains(t *testing.T, directory, want string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		contents, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(contents), want) {
			return
		}
	}
	t.Fatalf("invocation logs do not contain %q", want)
}

func runVerifyWithContextOnPTY(t *testing.T, ctx context.Context, deviceRoot, logDirectory string) (int, []byte) {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 32, Cols: 120}); err != nil {
		_ = slave.Close()
		t.Fatal(err)
	}
	reader := readPTYOutput(master)
	previousStderr := os.Stderr
	os.Stderr = slave
	defer func() { os.Stderr = previousStderr }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")

	started := time.Now()
	invocation, err := logging.OpenInvocationLog(logging.InvocationOptions{
		Directory: logDirectory, Command: "verify", Version: "test",
		DeviceRoots: []string{deviceRoot}, Console: slave,
		Mode: logging.OutputFileOnly, StartedAt: started,
	})
	if err != nil {
		_ = slave.Close()
		t.Fatal(err)
	}
	restoreRuntime := setCommandRuntime(invocation.Logger(), slave, false, invocation, true)
	restorePlain := setCommandPlain(false)
	defer restoreRuntime()
	defer restorePlain()

	err = verify(ctx, []string{"--device-root", deviceRoot})
	outcome := "success"
	if err != nil {
		outcome = "failure"
	}
	if finishErr := invocation.Finish(outcome, time.Since(started)); finishErr != nil {
		t.Errorf("finish invocation log: %v", finishErr)
	}
	if closeErr := slave.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	return commandExitCode(err), collectPTYOutput(t, reader)
}

func readDeviceTree(t *testing.T, root string) map[string]string {
	t.Helper()
	entries := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		value := info.Mode().String()
		if info.Mode().IsRegular() {
			contents, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			value += ":" + string(contents)
		}
		entries[relative] = value
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}
