package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/logging"
)

func TestRunCLIWritesSuccessAndFailureInvocationLogs(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)

	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantOut  string
		wantErr  string
	}{
		{name: "version", args: []string{"version"}, wantOut: "podsync dev\n", wantErr: "Command outcome: success"},
		{name: "unrecognized secret argument", args: []string{"--api-key=top-secret"}, wantCode: 1, wantErr: "Command outcome: failure"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			code, stdout, stderr := runCLIWithCapturedStreams(t, test.args)
			if code != test.wantCode {
				t.Fatalf("runCLI() exit code = %d, want %d; stderr: %s", code, test.wantCode, stderr)
			}
			if stdout != test.wantOut {
				t.Fatalf("stdout = %q, want %q", stdout, test.wantOut)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("stderr does not contain %q: %s", test.wantErr, stderr)
			}
		})
	}

	entries, err := os.ReadDir(logDirectory)
	if err != nil {
		t.Fatal(err)
	}
	if got := countLogs(entries); got != 2 {
		t.Fatalf("invocation logs = %d, want two", got)
	}
	var foundSafeCommand bool
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		contents, err := os.ReadFile(filepath.Join(logDirectory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(contents), "top-secret") || strings.Contains(entry.Name(), "top-secret") {
			t.Fatalf("invocation log exposed an argument value: %s", contents)
		}
		if strings.Contains(string(contents), "command unknown") {
			foundSafeCommand = true
		}
	}
	if !foundSafeCommand {
		t.Fatal("unknown command invocation was not recorded with a safe command label")
	}
}

func TestRunCLIKeepsPersistentLoggingWhenMountDiscoveryFails(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	previousDetector := invocationPotentialDeviceRoots
	invocationPotentialDeviceRoots = func() ([]string, error) {
		return nil, errors.New("synthetic mount discovery failure")
	}
	t.Cleanup(func() { invocationPotentialDeviceRoots = previousDetector })

	code, stdout, stderr := runCLIWithCapturedStreams(t, []string{"version"})
	if code != 0 || stdout != "podsync dev\n" {
		t.Fatalf("runCLI() exit/stdout = %d/%q, want successful version output", code, stdout)
	}
	if !strings.Contains(stderr, "Mounted device discovery unavailable") {
		t.Fatalf("stderr does not report mount discovery failure: %q", stderr)
	}

	entries, err := os.ReadDir(logDirectory)
	if err != nil {
		t.Fatal(err)
	}
	if count := countLogs(entries); count != 1 {
		t.Fatalf("invocation logs = %d, want one despite mount discovery failure", count)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		contents, err := os.ReadFile(filepath.Join(logDirectory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(contents), "synthetic mount discovery failure") {
			t.Fatalf("persistent log omits mount discovery warning: %s", contents)
		}
	}
}

func TestRunCLIQuietPreservesExplicitStdoutAndPersistentLog(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)

	for _, args := range [][]string{{"--quiet", "version"}, {"version", "--quiet"}, {"-q", "version"}, {"version", "-q"}} {
		code, stdout, stderr := runCLIWithCapturedStreams(t, args)
		if code != 0 {
			t.Fatalf("runCLI(%v) exit code = %d", args, code)
		}
		if stdout != "podsync dev\n" {
			t.Fatalf("runCLI(%v) stdout = %q, want version output", args, stdout)
		}
		if stderr != "" {
			t.Fatalf("runCLI(%v) stderr = %q, want quiet output", args, stderr)
		}
	}

	entries, err := os.ReadDir(logDirectory)
	if err != nil {
		t.Fatal(err)
	}
	if got := countLogs(entries); got != 4 {
		t.Fatalf("quiet invocation logs = %d, want four", got)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		contents, err := os.ReadFile(filepath.Join(logDirectory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(contents), "Command outcome: success") {
			t.Errorf("quiet invocation log missing outcome: %s", contents)
		}
	}
}

func TestRunCLIInvalidPlainValueShowsUpdateUsageAndKeepsLog(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	code, stdout, stderr := runCLIWithCapturedStreams(t, []string{"update", "--plain=invalid"})
	if code != 1 || stdout != "" {
		t.Fatalf("invalid plain option exit/stdout = %d/%q, want error without stdout", code, stdout)
	}
	for _, want := range []string{"invalid value for --plain", "Usage: podsync update", "-p, --plain", "-q, --quiet"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("invalid plain option stderr omits %q: %q", want, stderr)
		}
	}
	entries, err := os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != 1 {
		t.Fatalf("invalid plain option invocation logs = %v, error %v; want one log", entries, err)
	}
}

func TestRunCLIRemovedCommandsAreRejected(t *testing.T) {
	invocationTestLogDirectory(t)
	for _, args := range [][]string{
		{"reconcile"},
		{"playlist"},
		{"briefing"},
		{"feed", "list"},
	} {
		code, stdout, stderr := runCLIWithCapturedStreams(t, args)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "unknown command") {
			t.Errorf("runCLI(%v) = %d, stdout %q, stderr %q; want exit 1, no stdout, unknown-command diagnostic", args, code, stdout, stderr)
		}
	}
}

func TestRunCLIRetainedHelpQuietAndMalformedGlobalOptionContracts(t *testing.T) {
	invocationTestLogDirectory(t)

	code, stdout, stderr := runCLIWithCapturedStreams(t, []string{"help", "sync"})
	if code != 0 || !strings.Contains(stdout, "Usage: podsync sync") || strings.Contains(stderr, "Usage: podsync sync") {
		t.Fatalf("sync help = %d, stdout %q, stderr %q; want command help on stdout", code, stdout, stderr)
	}

	code, stdout, stderr = runCLIWithCapturedStreams(t, []string{"--quiet", "help", "sync"})
	if code != 0 || !strings.Contains(stdout, "Usage: podsync sync") || stderr != "" {
		t.Fatalf("quiet sync help = %d, stdout %q, stderr %q; want explicit stdout and silent stderr", code, stdout, stderr)
	}

	for _, test := range []struct {
		command string
	}{
		{command: "refresh"},
		{command: "sync"},
	} {
		args := []string{test.command, "--quiet=invalid"}
		code, stdout, stderr = runCLIWithCapturedStreams(t, args)
		if code != 1 || stdout != "" ||
			!strings.Contains(stderr, "invalid value for --quiet") ||
			!strings.Contains(stderr, "Usage: podsync "+test.command) {
			t.Errorf("runCLI(%v) = %d, stdout %q, stderr %q; want command-specific usage and exit 1", args, code, stdout, stderr)
		}
	}

	code, stdout, stderr = runCLIWithCapturedStreams(t, []string{"--quiet", "sync", "--quiet=invalid"})
	if code != 1 || stdout != "" || stderr != "" {
		t.Fatalf("quiet malformed option = %d, stdout %q, stderr %q; want exit 1 and silent streams", code, stdout, stderr)
	}
}

func TestRunCLIContinuesWhenPersistentLogCannotBeCreated(t *testing.T) {
	blockedHome := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blockedHome, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", blockedHome)
	t.Setenv("XDG_STATE_HOME", blockedHome)
	code, stdout, stderr := runCLIWithCapturedStreams(t, []string{"version"})
	if code != 0 {
		t.Fatalf("runCLI() exit code = %d, want success", code)
	}
	if stdout != "podsync dev\n" {
		t.Fatalf("stdout = %q, want version output", stdout)
	}
	if !strings.Contains(stderr, "Persistent invocation logging unavailable") {
		t.Fatalf("stderr does not warn about unavailable persistent logging: %q", stderr)
	}
}

func invocationTestLogDirectory(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	stateHome := filepath.Join(home, "state")
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", stateHome)
	directory, err := logging.LogDirectory(runtime.GOOS, home, stateHome)
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func countLogs(entries []os.DirEntry) int {
	count := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".log") {
			count++
		}
	}
	return count
}

func runCLIWithCapturedStreams(t *testing.T, args []string) (int, string, string) {
	t.Helper()
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderrReader, stderrWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previousStdout, previousStderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdoutWriter, stderrWriter
	code := runCLI(args)
	_ = stdoutWriter.Close()
	_ = stderrWriter.Close()
	os.Stdout, os.Stderr = previousStdout, previousStderr
	stdout, stdoutErr := io.ReadAll(stdoutReader)
	stderr, stderrErr := io.ReadAll(stderrReader)
	_ = stdoutReader.Close()
	_ = stderrReader.Close()
	if stdoutErr != nil {
		t.Fatal(stdoutErr)
	}
	if stderrErr != nil {
		t.Fatal(stderrErr)
	}
	return code, string(stdout), string(stderr)
}
