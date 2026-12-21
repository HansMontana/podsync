package main

import (
	"os"
	"strings"
	"testing"
)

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
