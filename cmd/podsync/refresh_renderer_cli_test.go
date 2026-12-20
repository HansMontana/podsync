package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/domain/curation"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
)

func TestRunCLIRefreshShowsPreRendererWarnings(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	if err := os.MkdirAll(logDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-time.Hour)
	retentionFailureLog := ""
	for index := 0; index < 10; index++ {
		stamp := base.Add(time.Duration(index) * time.Minute).Format("2006-01-02_150405.000000000Z")
		path := filepath.Join(logDirectory, fmt.Sprintf("%s_refresh_%08d.log", stamp, index))
		if err := os.WriteFile(path, []byte("old invocation"), 0o600); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			retentionFailureLog = filepath.Base(path)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
		}
	}

	deviceRoot := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device.toml")
	writeDeviceConfigFixture(t, configPath, curation.Config{})
	installDeviceConfigForTest(t, deviceRoot, configPath)

	previousDetector := invocationPotentialDeviceRoots
	invocationPotentialDeviceRoots = func() ([]string, error) {
		return nil, errors.New("synthetic mount discovery warning")
	}
	t.Cleanup(func() { invocationPotentialDeviceRoots = previousDetector })

	code, output := runCLIOnPTY(t, []string{"refresh", "--device-root", deviceRoot})
	text := string(output)
	if code != 0 {
		t.Fatalf("interactive refresh exit = %d, want success:\n%s", code, text)
	}
	warnings := []string{"synthetic mount discovery warning"}
	if os.Geteuid() != 0 {
		warnings = append(warnings, "Could not apply invocation log retention")
	}
	for _, warning := range warnings {
		if !strings.Contains(text, warning) {
			t.Errorf("pre-renderer warning %q was hidden:\n%s", warning, text)
		}
	}
	if os.Geteuid() != 0 {
		if got := strings.Count(text, retentionFailureLog); got != 1 {
			t.Errorf("underlying retention failure %q appeared %d times, want one:\n%s", retentionFailureLog, got, text)
		}
		warningIndex := strings.Index(text, retentionFailureLog)
		rendererIndex := strings.Index(text, "\x1b[?25l")
		if warningIndex < 0 || rendererIndex < 0 || warningIndex >= rendererIndex {
			t.Errorf("underlying retention failure did not precede renderer startup (failure %d, renderer %d):\n%s", warningIndex, rendererIndex, text)
		}
	}
	if !strings.Contains(text, "Final refresh summary follows") || !strings.Contains(text, "Refresh complete") {
		t.Fatalf("interactive refresh did not otherwise complete successfully:\n%s", text)
	}
}

func TestRunCLIRefreshPlainQuietAndRedirectedOutput(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	missingRoot := filepath.Join(t.TempDir(), "not-mounted")
	code, output := runCLIOnPTY(t, []string{"refresh", "--device-root", missingRoot})
	if code != 1 || !strings.Contains(string(output), "Final refresh summary follows") || !strings.Contains(string(output), "Refresh failed") {
		t.Fatalf("interactive refresh exit/output = %d/%q, want refresh-specific fatal summary", code, output)
	}
	if !strings.Contains(string(output), "Starting podsync") {
		t.Fatalf("interactive refresh hid diagnostics before the renderer took ownership: %q", output)
	}

	for _, args := range [][]string{
		{"refresh", "--device-root", missingRoot, "-p"},
		{"refresh", "--device-root", missingRoot, "--plain"},
	} {
		code, output := runCLIOnPTY(t, args)
		text := string(output)
		if code != 1 || strings.ContainsRune(text, '\x1b') {
			t.Errorf("plain refresh %v exit/output = %d/%q, want fatal append-only output", args, code, output)
		}
		if !strings.Contains(text, "Starting podsync") || !strings.Contains(text, "Command failed") {
			t.Errorf("plain refresh %v omitted append-only diagnostics: %q", args, output)
		}
	}

	code, output = runCLIOnPTY(t, []string{"refresh", "--device-root", missingRoot, "--plain", "--quiet"})
	if code != 1 || len(output) != 0 {
		t.Fatalf("quiet plain refresh exit/output = %d/%q, want fatal and silent stderr", code, output)
	}
	code, stdout, stderr := runCLIWithCapturedStreams(t, []string{"refresh", "--device-root", missingRoot})
	if code != 1 || stdout != "" || strings.ContainsRune(stderr, '\x1b') || !strings.Contains(stderr, "Starting podsync") {
		t.Fatalf("redirected refresh output = %d/%q/%q, want append-only fatal diagnostics", code, stdout, stderr)
	}

	entries, err := os.ReadDir(logDirectory)
	if err != nil || countLogs(entries) != 5 {
		t.Fatalf("refresh invocation logs = %v, error %v; want five", entries, err)
	}
}

func TestRefreshRendersControlledLiveFeedAndFinalSummary(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		close(requestStarted)
		<-releaseRequest
		writer.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprint(writer, `<rss version="2.0"><channel><title>News</title><link>https://example.com</link><description>News</description></channel></rss>`)
	}))
	defer server.Close()

	deviceRoot := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device.toml")
	writeDeviceConfigFixture(t, configPath, curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: server.URL + "/news.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst}},
	})
	installDeviceConfigForTest(t, deviceRoot, configPath)

	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 32, Cols: 120}); err != nil {
		_ = slave.Close()
		t.Fatal(err)
	}
	chunks := readPTYChunks(master)
	previousStderr := os.Stderr
	os.Stderr = slave
	defer func() { os.Stderr = previousStderr }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")

	logDirectory := invocationTestLogDirectory(t)
	invocation, err := logging.OpenInvocationLog(logging.InvocationOptions{
		Directory: logDirectory, Command: "refresh", Version: "test",
		DeviceRoots: []string{deviceRoot}, Console: slave,
		Mode: logging.OutputFileOnly, StartedAt: time.Now(),
	})
	if err != nil {
		_ = slave.Close()
		t.Fatal(err)
	}
	restoreRuntime := setCommandRuntime(invocation.Logger(), slave, false, invocation, true)
	restorePlain := setCommandPlain(false)
	defer restorePlain()
	defer restoreRuntime()

	ctx := withHTTPClient(withHostConfig(context.Background(), hostconfig.Default()), server.Client())
	started := time.Now()
	done := make(chan error, 1)
	go func() {
		done <- refresh(ctx, []string{"--device-root", deviceRoot})
	}()
	released := false
	release := func() {
		if !released {
			close(releaseRequest)
			released = true
		}
	}
	defer release()

	select {
	case <-requestStarted:
	case <-done:
		t.Fatal("refresh returned before the controlled feed request started")
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not start the controlled feed request")
	}

	var output []byte
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for !strings.Contains(ansi.Strip(string(output)), "fetching") {
		select {
		case chunk, ok := <-chunks:
			if !ok {
				t.Fatal("interactive refresh output ended before live feed activity appeared")
			}
			output = append(output, chunk...)
		case <-timeout.C:
			t.Fatalf("interactive refresh did not render the active request:\n%s", ansi.Strip(string(output)))
		}
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			_ = invocation.Finish("failure", time.Since(started))
			t.Fatalf("interactive refresh returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("interactive refresh did not finish after releasing the feed")
	}
	if err := invocation.Finish("success", time.Since(started)); err != nil {
		t.Fatalf("finish invocation log: %v", err)
	}
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	for chunk := range chunks {
		output = append(output, chunk...)
	}
	text := string(output)
	plainText := ansi.Strip(text)
	for _, want := range []string{"Final refresh summary follows", "Refresh complete", "1 refreshed", "0 failed", "Refresh podcast feeds", "Diagnostic log"} {
		if !strings.Contains(plainText, want) {
			t.Errorf("interactive refresh output omits %q:\n%s", want, plainText)
		}
	}
	for _, irrelevant := range []string{"Select episodes", "Rockbox", "Verify managed files", "Transferred files", "Playlists"} {
		if strings.Contains(plainText, irrelevant) {
			t.Errorf("interactive refresh output contains unrelated stage %q:\n%s", irrelevant, plainText)
		}
	}
	if strings.Contains(text, "\x1b[?1049h") || strings.Contains(text, "\x1b[?1049l") {
		t.Fatalf("interactive refresh used the alternate screen: %q", text)
	}
}
