package logging

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLoggerFormatsReadableTimestampedLines(t *testing.T) {
	var output bytes.Buffer
	logger := &Logger{
		output: &output,
		now: func() time.Time {
			return time.Date(2026, 8, 17, 12, 51, 28, 508000000, time.FixedZone("CEST", 2*60*60))
		},
		component: "sync",
		mu:        &sync.Mutex{},
	}

	logger.Info("Starting sync")
	logger.Warn("Keeping existing file")
	logger.Error("Sync failed")

	want := "2026-08-17T12:51:28.508+02:00\tINFO\tsync\tStarting sync\n" +
		"2026-08-17T12:51:28.508+02:00\tWARN\tsync\tKeeping existing file\n" +
		"2026-08-17T12:51:28.508+02:00\tERROR\tsync\tSync failed\n"
	if output.String() != want {
		t.Fatalf("got %q, want %q", output.String(), want)
	}
}

func TestLoggerUsesFixedMillisecondTimestampWidthIncludingUTC(t *testing.T) {
	var output bytes.Buffer
	logger := &Logger{
		output: &output,
		now: func() time.Time {
			return time.Date(2026, 8, 17, 12, 51, 28, 0, time.UTC)
		},
		component: "sync",
		mu:        &sync.Mutex{},
	}
	logger.Info("UTC timestamp")

	const timestamp = "2026-08-17T12:51:28.000+00:00"
	want := timestamp + "\tINFO\tsync\tUTC timestamp\n"
	if output.String() != want {
		t.Fatalf("got %q, want %q", output.String(), want)
	}
	if len(timestamp) != len("2026-08-17T12:51:28.508+02:00") {
		t.Fatalf("UTC timestamp width = %d, want the same fixed width", len(timestamp))
	}
}

func TestLoggerComponentsShareSynchronizedOutput(t *testing.T) {
	var output bytes.Buffer
	base := &Logger{output: &output, now: time.Now, mu: &sync.Mutex{}}
	syncLogger := base.WithComponent("sync")
	deviceLogger := base.WithComponent("device")

	var writers sync.WaitGroup
	for i := 0; i < 20; i++ {
		writers.Add(2)
		go func() {
			defer writers.Done()
			syncLogger.Info("sync message")
		}()
		go func() {
			defer writers.Done()
			deviceLogger.Warn("device message")
		}()
	}
	writers.Wait()

	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 40 {
		t.Fatalf("got %d log lines, want 40", len(lines))
	}
	for _, line := range lines {
		if (!strings.Contains(line, "\tINFO\t") && !strings.Contains(line, "\tWARN\t")) || (!strings.Contains(line, "\tsync\t") && !strings.Contains(line, "\tdevice\t")) {
			t.Fatalf("malformed log line %q", line)
		}
	}
}

func TestLoggerRedactsURLsAndEscapesControlCharacters(t *testing.T) {
	var output bytes.Buffer
	logger := New(&output).WithComponent("test")
	logger.Warn("fetch https://reader:password@example.com/audio?token=secret#fragment \x1b[31m\nnext")

	got := output.String()
	if strings.Contains(got, "password") || strings.Contains(got, "token=secret") || strings.Contains(got, "fragment") {
		t.Fatalf("diagnostic retained URL credentials or query data: %q", got)
	}
	if strings.ContainsRune(got, '\x1b') || strings.Contains(got, "\nnext") {
		t.Fatalf("diagnostic contains control characters or extra lines: %q", got)
	}
	if !strings.Contains(got, `https://example.com/audio`) || !strings.Contains(got, `\u001b[31m\nnext`) {
		t.Fatalf("redacted diagnostic lost useful context or escaping: %q", got)
	}
}

func TestLoggerRedactsCredentialAssignments(t *testing.T) {
	var output bytes.Buffer
	New(&output).Error(`unknown options --token=top-secret --password hunter2 --api-key='quoted secret value' --access-token="quoted token" --client-secret="quoted \"hidden\" payload" Authorization: Bearer abc123`)
	for _, secret := range []string{"top-secret", "hunter2", "quoted secret value", "quoted token", "hidden", "payload", "Bearer abc123"} {
		if strings.Contains(output.String(), secret) {
			t.Fatalf("diagnostic retained credential %q: %s", secret, output.String())
		}
	}
	for _, want := range []string{"--token=<redacted>", "--password <redacted>", "--api-key=<redacted>", "--access-token=<redacted>", "Authorization: <redacted>"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("diagnostic does not contain %q: %s", want, output.String())
		}
	}
}
