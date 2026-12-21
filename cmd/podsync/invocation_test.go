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

func TestRunCLIQuietRemainsGlobalAroundCommandOptionErrors(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		wantCode     int
		wantStdout   string
		wantLogCount int
		wantLog      string
	}{
		{
			name:     "positional stops command option parsing",
			args:     []string{"verify", "unexpected", "--d", "--quiet"},
			wantCode: 1, wantLogCount: 1, wantLog: "Command failed: unexpected argument",
		},
		{
			name:     "unregistered option does not consume quiet",
			args:     []string{"verify", "--c", "--quiet"},
			wantCode: 1, wantLogCount: 1, wantLog: "flag provided but not defined: -c",
		},
		{
			name:     "reported unknown option leaves later options to quiet preprocessing",
			args:     []string{"verify", "--c", "--d", "--quiet"},
			wantCode: 1, wantLogCount: 1, wantLog: "flag provided but not defined: -c",
		},
		{
			name:     "invalid value stops later value consumption",
			args:     []string{"update", "--max-download-mib", "invalid", "--device-root", "--quiet"},
			wantCode: 1, wantLogCount: 1, wantLog: "invalid value",
		},
		{
			name:       "registered root preserves plain-looking value for successful help",
			args:       []string{"verify", "--d", "--plain", "--help"},
			wantStdout: "Usage: podsync verify", wantLogCount: 0,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logDirectory := invocationTestLogDirectory(t)
			code, stdout, stderr := runCLIWithCapturedStreams(t, test.args)
			stdoutMatches := stdout == test.wantStdout
			if test.wantStdout != "" {
				stdoutMatches = strings.Contains(stdout, test.wantStdout)
			}
			if code != test.wantCode || !stdoutMatches || stderr != "" {
				t.Fatalf("runCLI(%v) = %d/%q/%q; want code %d, stdout %q, quiet stderr", test.args, code, stdout, stderr, test.wantCode, test.wantStdout)
			}
			entries, err := os.ReadDir(logDirectory)
			if err != nil && !(test.wantLogCount == 0 && errors.Is(err, os.ErrNotExist)) {
				t.Fatal(err)
			}
			if count := countLogs(entries); count != test.wantLogCount {
				t.Fatalf("invocation log count = %d, want %d", count, test.wantLogCount)
			}
			if test.wantLog != "" {
				assertInvocationLogContains(t, logDirectory, test.wantLog)
			}
		})
	}
}

func TestRunCLIInvalidPlainValueShowsCommandUsageAndKeepsLog(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	for _, command := range []string{"refresh", "update"} {
		t.Run(command, func(t *testing.T) {
			code, stdout, stderr := runCLIWithCapturedStreams(t, []string{command, "--plain=invalid"})
			if code != 1 || stdout != "" {
				t.Fatalf("invalid plain option exit/stdout = %d/%q, want error without stdout", code, stdout)
			}
			for _, want := range []string{"invalid value for --plain", "Usage: podsync " + command, "-p, --plain", "-q, --quiet"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("invalid plain option stderr omits %q: %q", want, stderr)
				}
			}
		})
	}
	entries, err := os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != 2 {
		t.Fatalf("invalid plain option invocation logs = %v, error %v; want one per command", entries, err)
	}
}

func TestRunCLIHelpSkipsPersistentLogging(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "no arguments", want: "Usage: podsync <command>"},
		{name: "help", args: []string{"help"}, want: "Usage: podsync <command>"},
		{name: "short option", args: []string{"-h"}, want: "Usage: podsync <command>"},
		{name: "long option", args: []string{"--help"}, want: "Usage: podsync <command>"},
		{name: "help topic", args: []string{"help", "sync"}, want: "Usage: podsync sync"},
		{name: "quiet after help topic", args: []string{"help", "sync", "-q"}, want: "Usage: podsync sync"},
		{name: "quiet after update help topic", args: []string{"help", "update", "-q"}, want: "Usage: podsync update"},
		{name: "version help topic", args: []string{"help", "version"}, want: "Usage: podsync version or podsync -V, --version"},
		{name: "command option", args: []string{"sync", "--help"}, want: "Usage: podsync sync"},
		{name: "single-dash plain command option", args: []string{"refresh", "-plain", "--help"}, want: "Usage: podsync refresh"},
		{name: "valid option before command help", args: []string{"sync", "--device-root", "/unused", "--help"}, want: "Usage: podsync sync"},
		{name: "verify help ends required-value validation after quiet preprocessing", args: []string{"verify", "--help", "-d", "-q", "--"}, want: "Usage: podsync verify"},
		{name: "refresh help ends required-value validation after quiet preprocessing", args: []string{"refresh", "--help", "-d", "-q", "--"}, want: "Usage: podsync refresh"},
		{name: "update help ends required-value validation after quiet preprocessing", args: []string{"update", "--help", "-d", "-q", "--"}, want: "Usage: podsync update"},
		{name: "status help ends required-value validation after quiet preprocessing", args: []string{"status", "--help", "-d", "-q", "--"}, want: "Usage: podsync status"},
		{name: "sync help ends required-value validation after quiet preprocessing", args: []string{"sync", "--help", "-d", "-q", "--"}, want: "Usage: podsync sync"},
		{name: "refresh plain option", args: []string{"refresh", "--plain", "--help"}, want: "-p, --plain"},
		{name: "update plain option", args: []string{"update", "--plain", "--help"}, want: "-p, --plain"},
		{name: "sync plain option", args: []string{"sync", "--plain", "--help"}, want: "-p, --plain"},
		{name: "quiet help", args: []string{"--quiet", "help", "sync"}, want: "Usage: podsync sync"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logDirectory := invocationTestLogDirectory(t)
			stateHome := os.Getenv("XDG_STATE_HOME")

			code, stdout, stderr := runCLIWithCapturedStreams(t, test.args)
			if code != 0 {
				t.Fatalf("runCLI(%v) exit code = %d, want 0; stderr: %q", test.args, code, stderr)
			}
			if !strings.Contains(stdout, test.want) {
				t.Fatalf("stdout = %q, want help containing %q", stdout, test.want)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
			for _, path := range []string{logDirectory, stateHome} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("successful help created %q (stat error %v)", path, err)
				}
			}
		})
	}
}

func TestRunCLIHelpDoesNotCrossEndOfOptionsForRequiredValues(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	code, stdout, stderr := runCLIWithCapturedStreams(t, []string{"verify", "-d", "--", "--help", "-q"})
	if code != 1 || !strings.Contains(stdout, "flag needs an argument") || stderr == "" {
		t.Fatalf("runCLI(verify -d -- --help -q) = %d/%q/%q; want required-value failure with diagnostics", code, stdout, stderr)
	}
	entries, err := os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != 1 {
		t.Fatalf("delimiter-boundary invocation logs = %v, error %v; want one failure log", entries, err)
	}
	assertInvocationLogContains(t, logDirectory, "flag needs an argument")
}

func TestRunCLIQuietAfterPositionalArgumentSuppressesDiagnostics(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	for _, command := range []string{"refresh", "update", "sync"} {
		t.Run(command, func(t *testing.T) {
			code, stdout, stderr := runCLIWithCapturedStreams(t, []string{command, "unexpected", "-q"})
			if code != 1 || stdout != "" || stderr != "" {
				t.Fatalf("runCLI(%v) = %d, stdout %q, stderr %q; want quiet unexpected-argument failure", command, code, stdout, stderr)
			}
		})
	}
	entries, err := os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != 3 {
		t.Fatalf("quiet unexpected-argument invocation logs = %v, error %v; want one per command", entries, err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		contents, err := os.ReadFile(filepath.Join(logDirectory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(contents), "Command failed: unexpected argument") {
			t.Errorf("quiet invocation log %q omitted the expected argument error: %s", entry.Name(), contents)
		}
	}
}

func TestRunCLILoneHyphenStopsPlainOptionPreprocessing(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	code, stdout, stderr := runCLIWithCapturedStreams(t, []string{"refresh", "-", "-plain=maybe"})
	if code != 1 || stdout != "" || !strings.Contains(stderr, "unexpected argument") ||
		strings.Contains(stderr, "invalid value for --plain") {
		t.Fatalf("runCLI(refresh - -plain=maybe) = %d, stdout %q, stderr %q; want unexpected-argument error", code, stdout, stderr)
	}
	entries, err := os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != 1 {
		t.Fatalf("lone-hyphen invocation logs = %v, error %v; want one", entries, err)
	}
}

func TestRunCLIPlainPreprocessingPreservesHelpOrdering(t *testing.T) {
	for _, command := range []string{"refresh", "update", "sync"} {
		t.Run(command, func(t *testing.T) {
			t.Run("help before invalid plain", func(t *testing.T) {
				logDirectory := invocationTestLogDirectory(t)
				code, stdout, stderr := runCLIWithCapturedStreams(t, []string{command, "--help", "-plain=maybe"})
				if code != 0 || !strings.Contains(stdout, "Usage: podsync "+command) || stderr != "" {
					t.Fatalf("help-before-invalid exit/stdout/stderr = %d/%q/%q; want successful help only on stdout", code, stdout, stderr)
				}
				if _, err := os.Stat(logDirectory); !os.IsNotExist(err) {
					t.Fatalf("successful help created invocation-log directory: %v", err)
				}
			})

			t.Run("invalid plain before help", func(t *testing.T) {
				logDirectory := invocationTestLogDirectory(t)
				code, stdout, stderr := runCLIWithCapturedStreams(t, []string{command, "-plain=maybe", "--help"})
				if code != 1 || stdout != "" || !strings.Contains(stderr, "invalid value for --plain") {
					t.Fatalf("invalid-before-help exit/stdout/stderr = %d/%q/%q; want invalid-value error", code, stdout, stderr)
				}
				entries, err := os.ReadDir(logDirectory)
				if err != nil || countLogs(entries) != 1 {
					t.Fatalf("invalid-before-help invocation logs = %v, error %v; want one", entries, err)
				}
			})
		})
	}
}

func TestRunCLIArgumentErrorsKeepDiagnosticsAndPersistentLogs(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStdout string
		wantStderr string
	}{
		{name: "unknown help topic", args: []string{"help", "not-a-command"}, wantStderr: "unknown help topic"},
		{name: "version command help is unsupported", args: []string{"version", "--help"}, wantStderr: "unexpected argument"},
		{name: "missing required config", args: []string{"validate-device-config"}, wantStderr: "--config is required"},
		{name: "missing option value", args: []string{"sync", "--device-root", "--"}, wantStderr: "flag needs an argument: --device-root"},
		{name: "invalid command option", args: []string{"sync", "--not-a-real-option"}, wantStderr: "flag provided but not defined"},
		{name: "help token consumed as invalid value", args: []string{"sync", "--max-download-mib", "--help"}, wantStdout: "invalid value"},
		{name: "help token after option terminator", args: []string{"sync", "--device-root", "--", "--help"}, wantStdout: "flag needs an argument: --device-root"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logDirectory := invocationTestLogDirectory(t)

			code, stdout, stderr := runCLIWithCapturedStreams(t, test.args)
			if code != 1 {
				t.Fatalf("runCLI(%v) exit code = %d, want 1; stdout %q stderr %q", test.args, code, stdout, stderr)
			}
			if test.wantStdout == "" && stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			} else if test.wantStdout != "" && !strings.Contains(stdout, test.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout, test.wantStdout)
			}
			if test.wantStderr != "" && !strings.Contains(stderr, test.wantStderr) {
				t.Errorf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if !strings.Contains(stderr, "Command failed") {
				t.Errorf("stderr omits logged failure: %q", stderr)
			}
			entries, err := os.ReadDir(logDirectory)
			if err != nil {
				t.Fatalf("read invocation log directory: %v", err)
			}
			if got := countLogs(entries); got != 1 {
				t.Fatalf("invocation logs = %d, want one", got)
			}
		})
	}
}

func TestRunCLIMalformedGlobalOptionContracts(t *testing.T) {
	invocationTestLogDirectory(t)
	var code int
	var stdout, stderr string
	for _, command := range []string{"refresh", "sync"} {
		args := []string{command, "--quiet=invalid"}
		code, stdout, stderr = runCLIWithCapturedStreams(t, args)
		if code != 1 || stdout != "" ||
			!strings.Contains(stderr, "invalid value for --quiet") ||
			!strings.Contains(stderr, "Usage: podsync "+command) {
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
