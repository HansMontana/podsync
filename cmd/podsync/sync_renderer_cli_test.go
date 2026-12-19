package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
)

func TestRunCLISyncUsesInteractiveSummaryWithoutUpdateOnlyStages(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	root, _, _, _, _ := prepareTrashSyncFixture(t)

	code, output := runCLIOnPTY(t, []string{"sync", "--device-root", root})
	if code != 0 {
		t.Fatalf("sync exit code = %d, want success; stderr:\n%s", code, output)
	}
	text := string(output)
	for _, want := range []string{
		"Final sync summary follows",
		"Select episodes and playlists",
		"Compare selected episodes",
		"Acquire and prepare media",
		"Transfer media",
		"Update playlists",
		"Reconcile managed files",
		"Sync complete",
		"Diagnostic log",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("interactive sync output omits %q:\n%s", want, text)
		}
	}
	for _, irrelevant := range []string{"Feeds", "Verified files", "Verify managed files", "Final update summary"} {
		if strings.Contains(text, irrelevant) {
			t.Errorf("standalone sync output contains update-only stage %q:\n%s", irrelevant, text)
		}
	}
	if strings.Contains(text, "\x1b[?1049h") {
		t.Fatalf("sync switched to the alternate screen:\n%s", text)
	}
	entries, err := os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != 1 {
		t.Fatalf("interactive sync logs = %v, error %v; want one invocation log", entries, err)
	}
}

func TestRunCLISyncRendersFinalFailureInline(t *testing.T) {
	invocationTestLogDirectory(t)
	missingRoot := filepath.Join(t.TempDir(), "not-mounted")

	code, output := runCLIOnPTY(t, []string{"sync", "--device-root", missingRoot})
	text := string(output)
	if code != 1 || !strings.Contains(text, "Sync failed") || !strings.Contains(text, "Diagnostic log") {
		t.Fatalf("inline sync failure result (exit %d) = %q", code, text)
	}
	if strings.Contains(text, "Update failed") || strings.Contains(text, "Final update summary") {
		t.Fatalf("sync failure used update-specific presentation: %q", text)
	}
	if strings.Contains(text, "\x1b[?1049h") {
		t.Fatalf("sync switched to the alternate screen: %q", text)
	}
}

func TestRunCLISyncPlainAndQuietKeepAppendOnlyContracts(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	missingRoot := filepath.Join(t.TempDir(), "not-mounted")
	for _, args := range [][]string{
		{"sync", "--device-root", missingRoot, "-p"},
		{"sync", "--device-root", missingRoot, "--plain"},
	} {
		code, output := runCLIOnPTY(t, args)
		if code != 1 {
			t.Errorf("plain sync %v exit code = %d, want fatal 1", args, code)
		}
		if strings.ContainsRune(string(output), '\x1b') {
			t.Errorf("plain sync %v emitted terminal control sequences: %q", args, output)
		}
		if !strings.Contains(string(output), "Starting podsync") || !strings.Contains(string(output), "Command failed") {
			t.Errorf("plain sync %v did not preserve append-only diagnostics: %q", args, output)
		}
	}
	code, output := runCLIOnPTY(t, []string{"sync", "--device-root", missingRoot, "--quiet"})
	if code != 1 || len(output) != 0 {
		t.Fatalf("quiet sync exit/output = %d/%q, want fatal and silent stderr", code, output)
	}
	entries, err := os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != 3 {
		t.Fatalf("plain and quiet sync invocation logs = %v, error %v; want three", entries, err)
	}
}

func TestRunCLISyncDryRunAliasesKeepDetailedOutputAppendOnly(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	root, _, _, _, _ := prepareTrashSyncFixture(t)
	for _, alias := range []string{"-n", "--dry-run", "--no-action"} {
		code, output := runCLIOnPTY(t, []string{"sync", "--device-root", root, alias})
		if code != 0 {
			t.Fatalf("sync %s exit code = %d, want success; stderr:\n%s", alias, code, output)
		}
		text := string(output)
		if !strings.Contains(text, "Dry run summary") || !strings.Contains(text, "Dry run delete:") {
			t.Errorf("sync %s omitted detailed dry-run paths:\n%s", alias, text)
		}
		if strings.ContainsRune(text, '\x1b') || strings.Contains(text, "Final sync summary follows") {
			t.Errorf("sync %s used interactive presentation:\n%s", alias, text)
		}
		if !strings.Contains(text, "Command outcome: success") {
			t.Errorf("sync %s omitted append-only invocation outcome:\n%s", alias, text)
		}
	}
	entries, err := os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != 3 {
		t.Fatalf("dry-run sync invocation logs = %v, error %v; want three", entries, err)
	}
}

func TestRunCLISyncInvalidArgumentsStayVisibleBeforeRendererActivation(t *testing.T) {
	invocationTestLogDirectory(t)
	code, output := runCLIOnPTY(t, []string{"sync", "--not-a-real-option"})
	if code != 1 {
		t.Fatalf("invalid sync option exit code = %d, want fatal 1; stderr:\n%s", code, output)
	}
	text := string(output)
	if !strings.Contains(text, "flag provided but not defined") || !strings.Contains(text, "Command failed") {
		t.Fatalf("invalid sync diagnostics were hidden before renderer activation:\n%s", text)
	}
	if strings.Contains(text, "Final sync summary follows") || strings.Contains(text, "\x1b[?1049h") {
		t.Fatalf("invalid sync arguments started the renderer:\n%s", text)
	}
}

func runCLIOnPTY(t *testing.T, args []string) (int, []byte) {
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
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")
	code := runCLI(args)
	os.Stderr = previousStderr
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	return code, collectPTYOutput(t, reader)
}
