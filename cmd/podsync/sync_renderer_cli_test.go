package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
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
		"Transferred files",
		"none required",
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

func TestSyncPTYShowsControlledActiveDownloadRow(t *testing.T) {
	logDirectory := invocationTestLogDirectory(t)
	root, layout, config, episodes, resolver := prepareTrashSyncFixture(t)
	config.Briefings = nil
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)

	entered := make(chan struct{})
	releaseDownload := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-releaseDownload
		writer.Header().Set("Content-Type", "audio/mpeg")
		_, _ = writer.Write([]byte("synthetic controlled audio"))
	}))
	defer server.Close()

	episodes[3].Enclosure.URL = server.URL + "/controlled.mp3"
	repository, err := sqlitecatalog.NewSQLiteRepository(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	state, err := repository.Load()
	if err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	for index := range state.Episodes {
		if state.Episodes[index].IdentityKey() == episodes[3].IdentityKey() {
			state.Episodes[index].Enclosure.URL = episodes[3].Enclosure.URL
		}
	}
	if err := repository.Save(state); err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(episodes[3])))); err != nil {
		t.Fatal(err)
	}

	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := pty.Setsize(master, &pty.Winsize{Rows: 32, Cols: 120}); err != nil {
		_ = slave.Close()
		_ = master.Close()
		t.Fatal(err)
	}
	chunks := readPTYChunks(master)
	previousStderr := os.Stderr
	os.Stderr = slave
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")
	invocation, err := logging.OpenInvocationLog(logging.InvocationOptions{
		Directory: logDirectory,
		Command:   "sync",
		Console:   slave,
		Mode:      logging.OutputMirror,
	})
	if err != nil {
		os.Stderr = previousStderr
		_ = slave.Close()
		_ = master.Close()
		t.Fatal(err)
	}
	restoreRuntime := setCommandRuntime(invocation.Logger(), slave, false, invocation, true)

	done := make(chan error, 1)
	go func() {
		ctx := withHTTPClient(withHostConfig(context.Background(), hostconfig.Default()), server.Client())
		done <- sync(ctx, []string{"--device-root", root})
	}()
	released := false
	release := func() {
		if !released {
			close(releaseDownload)
			released = true
		}
	}
	commandDone := false
	runtimeRestored := false
	invocationFinished := false
	finishStatus := "success"
	defer func() {
		release()
		if !commandDone {
			<-done
		}
		os.Stderr = previousStderr
		if !runtimeRestored {
			restoreRuntime()
		}
		if !invocationFinished {
			_ = invocation.Finish(finishStatus, time.Second)
		}
		_ = slave.Close()
		_ = master.Close()
	}()

	select {
	case <-entered:
	case err := <-done:
		commandDone = true
		finishStatus = "failure"
		t.Fatalf("sync returned before controlled download began: %v", err)
	case <-time.After(10 * time.Second):
		release()
		t.Fatal("sync did not start the controlled download")
	}

	var output []byte
	renderedDownload := false
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for !renderedDownload {
		select {
		case chunk, ok := <-chunks:
			if !ok {
				release()
				t.Fatal("PTY output closed before the active download row was rendered")
			}
			output = append(output, chunk...)
			text := string(output)
			renderedDownload = strings.Contains(text, "Download") && strings.Contains(text, "Episode 4")
		case err := <-done:
			commandDone = true
			finishStatus = "failure"
			release()
			t.Fatalf("sync completed while controlled download was held: %v", err)
		case <-timeout.C:
			release()
			finishStatus = "failure"
			t.Fatalf("active download row was not rendered while the response was held:\n%s", output)
		}
	}

	release()
	commandErr := <-done
	commandDone = true
	if commandErr != nil {
		finishStatus = "failure"
	}
	if err := invocation.Finish(finishStatus, time.Second); err != nil {
		invocationFinished = true
		t.Fatal(err)
	}
	invocationFinished = true
	os.Stderr = previousStderr
	restoreRuntime()
	runtimeRestored = true
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	for chunk := range chunks {
		output = append(output, chunk...)
	}
	if err := master.Close(); err != nil {
		t.Fatal(err)
	}
	if commandErr != nil {
		t.Fatalf("sync with controlled download: %v", commandErr)
	}
	text := string(output)
	if !strings.Contains(text, "Download") || !strings.Contains(text, "Episode 4") {
		t.Fatalf("controlled PTY output omitted active preparation row:\n%s", text)
	}
	if strings.Contains(text, "\x1b[?1049h") {
		t.Fatalf("sync switched to the alternate screen:\n%s", text)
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
	root, layout, config, episodes, resolver := prepareTrashSyncFixture(t)
	config.Briefings = nil
	config.Trash = &curation.TrashConfig{Title: "Old Trash", Limit: 2}
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)
	trashState, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	trashState.Entries = []devicefs.TrashEntry{
		{
			Relative: resolver.RelativePathFor(episodes[1]), Identity: episodes[1].IdentityKey(),
			Title: episodes[1].Title, PublishedAt: episodes[1].PublishedAt,
			EnteredAt: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC),
		},
		{
			Relative: resolver.RelativePathFor(episodes[2]), Identity: episodes[2].IdentityKey(),
			Title: episodes[2].Title, PublishedAt: episodes[2].PublishedAt,
			EnteredAt: time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC),
		},
	}
	if err := layout.SaveTrashState(trashState); err != nil {
		t.Fatal(err)
	}
	addedPath := resolver.RelativePathFor(episodes[0])
	retainedPath := resolver.RelativePathFor(episodes[2])
	deletedPath := resolver.RelativePathFor(episodes[1])
	for _, alias := range []string{"-n", "--dry-run", "--no-action"} {
		code, output := runCLIOnPTY(t, []string{"sync", "--device-root", root, alias})
		if code != 0 {
			t.Fatalf("sync %s exit code = %d, want success; stderr:\n%s", alias, code, output)
		}
		text := string(output)
		for _, want := range []string{
			"Dry run summary",
			"Dry run Trash add: " + addedPath,
			"Dry run Trash retain: " + retainedPath,
			"Dry run delete: " + deletedPath,
		} {
			if !strings.Contains(text, want) {
				t.Errorf("sync %s omitted %q:\n%s", alias, want, text)
			}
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

func readPTYChunks(master *os.File) <-chan []byte {
	chunks := make(chan []byte, 32)
	go func() {
		defer close(chunks)
		buffer := make([]byte, 4096)
		for {
			count, err := master.Read(buffer)
			if count > 0 {
				chunks <- append([]byte(nil), buffer[:count]...)
			}
			if err != nil {
				return
			}
		}
	}()
	return chunks
}
