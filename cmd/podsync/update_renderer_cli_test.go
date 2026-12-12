package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/creack/pty"
)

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
