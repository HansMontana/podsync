package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/curation"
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
	warningIndex := strings.Index(text, "synthetic verify mount warning")
	rendererIndex := strings.Index(text, "\x1b[?25l")
	if warningIndex < 0 || rendererIndex < 0 || warningIndex >= rendererIndex {
		t.Errorf("pre-renderer warning was not visible before renderer startup:\n%s", text)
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
}

func TestVerifyPreservesBackgroundContextAndReadOnlyDevice(t *testing.T) {
	deviceRoot := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device.toml")
	writeDeviceConfigFixture(t, configPath, curation.Config{})
	installDeviceConfigForTest(t, deviceRoot, configPath)
	before := readDeviceTree(t, deviceRoot)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := verify(ctx, []string{"--device-root", deviceRoot}); err != nil {
		t.Fatalf("verify should retain background-context behavior: %v", err)
	}
	after := readDeviceTree(t, deviceRoot)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("verify changed device files:\nbefore=%v\nafter=%v", before, after)
	}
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
