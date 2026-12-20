package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/mediaops"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestInterruptedSyncWorkflowHandoffKeepsSkippedEpisodeUnresolved(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/failed" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "audio/ogg")
		_, _ = writer.Write([]byte("synthetic available media"))
	}))
	defer server.Close()
	failed := catalog.Episode{
		FeedID: 1, GUID: "failed", Title: "Failed acquisition",
		Enclosure: catalog.Enclosure{URL: server.URL + "/failed", Type: "audio/ogg"},
	}
	pending := catalog.Episode{
		FeedID: 1, GUID: "pending", Title: "Pending acquisition",
		Enclosure: catalog.Enclosure{URL: server.URL + "/pending", Type: "audio/ogg"},
	}
	progress := newSyncProgress(time.Now(), "")
	progress.SetSelected(2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	feedNames := map[int64]string{1: "News"}
	result, syncErr := applicationdevice.SyncEpisodes(
		ctx, server.Client(), t.TempDir(), t.TempDir(), []catalog.Episode{failed, pending},
		nil, nil, feedNames, media.Resolver{1: "news"},
		applicationdevice.EpisodeSyncOptions{
			MediaOps: mediaops.New(),
			Files:    devicefs.New(),
			ReportPreparation: func(event applicationdevice.PreparationEvent) {
				progress.HandlePreparation(event, feedNames)
			},
		},
		func(_ int, _ int, episode catalog.Episode, _ bool) {
			if episode.GUID == failed.GUID {
				cancel()
			}
		},
		progress.HandleFile,
		progress.AddWarning,
	)
	if !errors.Is(syncErr, context.Canceled) {
		t.Fatalf("interrupted sync error = %v, want cancellation", syncErr)
	}
	if result.Skipped != 1 || result.Preserved != 0 || len(result.Failures) != 1 {
		t.Fatalf("interrupted sync result = %+v, want one unclassified skipped episode", result)
	}

	progress.RecordEpisodeSyncResult(result, syncErr == nil)
	progress.Finish(syncErr)
	snapshot := progress.Snapshot()
	if snapshot.EpisodeResultsReady || snapshot.EpisodesUnavailable != 0 {
		t.Fatalf("workflow handoff classified an intermediate result as final: %+v", snapshot)
	}
	summary := strings.Join(strings.Fields(renderFinalUpdateSummary(snapshot, false)), " ")
	if !strings.Contains(summary, "Episodes unresolved 1 episode") ||
		strings.Contains(summary, "Episodes unavailable") ||
		!strings.Contains(summary, "Episode preparation incomplete: News: Failed acquisition:") {
		t.Fatalf("interrupted workflow summary was not neutral:\n%s", summary)
	}
}

func TestSyncWorkflowDoesNotInferNoTransferFromFailedAcquisition(t *testing.T) {
	root, layout, config, episodes, resolver := prepareTrashSyncFixture(t)
	config.Briefings = nil
	config.Trash = nil
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)

	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	episodes[3].Enclosure.URL = server.URL + "/missing.mp3"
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

	var diagnostics strings.Builder
	restoreRuntime := setCommandRuntime(logging.New(&diagnostics), io.Discard, true, nil, false)
	defer restoreRuntime()
	progress := newSyncProgress(time.Now(), "")
	ctx := withUpdateProgress(
		withHTTPClient(withHostConfig(context.Background(), hostconfig.Default()), server.Client()),
		progress,
	)
	err = syncDeviceContext(ctx, syncOptions{deviceRoot: root})
	if commandExitCode(err) != 2 {
		t.Fatalf("sync exit code = %d, error = %v; want finalized partial failure", commandExitCode(err), err)
	}
	progress.Finish(err)

	snapshot := progress.Snapshot()
	if !snapshot.EpisodeResultsReady || snapshot.EpisodesUnavailable != 1 {
		t.Fatalf("finalized failed-acquisition result = %+v", snapshot)
	}
	for _, phase := range snapshot.CompletedPhases {
		if phase.Name == "Transfer media" {
			t.Fatalf("failed acquisition produced an unsupported transfer conclusion: %+v", phase)
		}
	}
	summary := renderFinalUpdateSummary(snapshot, false)
	if strings.Contains(summary, "Transferred files") || strings.Contains(summary, "none required") {
		t.Fatalf("failed acquisition was presented as requiring no transfer:\n%s", summary)
	}
	if !strings.Contains(summary, "Episodes unavailable") || !strings.Contains(summary, "Episode unavailable:") {
		t.Fatalf("finalized acquisition failure lost its outcome diagnostic:\n%s", summary)
	}
}

func TestSyncWorkflowReportsPreservedReplacementFailureWithoutNoneRequiredTransfer(t *testing.T) {
	root, layout, config, episodes, resolver := prepareTrashSyncFixture(t)
	config.Briefings = nil
	config.Trash = nil
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)

	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	replacement := episodes[3]
	replacement.Enclosure.URL = server.URL + "/replacement.mp3"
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
		if state.Episodes[index].IdentityKey() == replacement.IdentityKey() {
			state.Episodes[index].Enclosure.URL = replacement.Enclosure.URL
		}
	}
	if err := repository.Save(state); err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	relative := resolver.RelativePathFor(replacement)
	if err := layout.SaveMediaSignatures(map[string]string{relative: "previous-delivery-signature"}); err != nil {
		t.Fatal(err)
	}

	var diagnostics strings.Builder
	restoreRuntime := setCommandRuntime(logging.New(&diagnostics), io.Discard, true, nil, false)
	defer restoreRuntime()
	progress := newSyncProgress(time.Now(), "")
	ctx := withUpdateProgress(
		withHTTPClient(withHostConfig(context.Background(), hostconfig.Default()), server.Client()),
		progress,
	)
	err = syncDeviceContext(ctx, syncOptions{deviceRoot: root})
	if commandExitCode(err) != 2 {
		t.Fatalf("sync exit code = %d, error = %v; want finalized partial failure", commandExitCode(err), err)
	}
	progress.Finish(err)

	snapshot := progress.Snapshot()
	if !snapshot.EpisodeResultsReady || snapshot.EpisodesPreserved != 1 || snapshot.EpisodesUnavailable != 0 {
		t.Fatalf("failed replacement was not recorded as preserved: %+v", snapshot)
	}
	if snapshot.NetworkDownloadFailures != 1 || snapshot.CopiesTotal != 0 || snapshot.CopiesCompleted != 0 {
		t.Fatalf("replacement failure/copy totals = retrieval failures %d, copies %d/%d",
			snapshot.NetworkDownloadFailures, snapshot.CopiesCompleted, snapshot.CopiesTotal)
	}
	if data, readErr := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative))); readErr != nil || string(data) != "audio" {
		t.Fatalf("existing media was not preserved: %q, error %v", data, readErr)
	}

	var transferPhase string
	for _, phase := range snapshot.CompletedPhases {
		if phase.Name == "Transfer media" {
			transferPhase = phase.Result
		}
	}
	if transferPhase == "" || strings.Contains(transferPhase, "none required") ||
		!strings.Contains(transferPhase, "0/0 files, 0 B") {
		t.Fatalf("transfer phase did not report zero observed copies accurately: %q", transferPhase)
	}
	summary := renderFinalUpdateSummary(snapshot, false)
	if strings.Contains(summary, "none required") || !strings.Contains(summary, "Transferred files") ||
		!strings.Contains(summary, "0/0 files, 0 B") ||
		!strings.Contains(summary, "Episode availability") || !strings.Contains(summary, "1 episode total") ||
		!strings.Contains(summary, "Existing media preserved") || !strings.Contains(summary, "Retrieval failures") {
		t.Fatalf("preserved replacement summary claimed no transfer was required or omitted preservation:\n%s", summary)
	}
}
