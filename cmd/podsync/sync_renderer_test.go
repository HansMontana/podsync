package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestSyncProgressSummaryUsesOnlyStandaloneSyncAccounting(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	progressState := newSyncProgress(time.Now(), "/logs/sync.log")
	progressState.SetTerminalSize(120, 24)
	progressState.SetDeviceReady("/media/HANSPOD")
	progressState.SetDeviceConfigReady()
	progressState.SetPlaybackReady()
	progressState.SetSelected(2)

	first := catalog.Episode{FeedID: 1, GUID: "first", Title: "Morning report"}
	shared := catalog.Episode{FeedID: 1, GUID: "shared", Title: "Deep ocean"}
	progressState.HandlePreparation(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCompared,
		Total: 2,
		Summary: applicationdevice.PreparationSummary{
			DownloadsNeeded: 2,
		},
	}, nil)
	events := []applicationdevice.PreparationEvent{
		{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: shared, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationDownloadStarted, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationDownloadProgress, Episode: first, Action: applicationdevice.PreparationDownload, Bytes: 512, TotalBytes: 1024},
		{Stage: applicationdevice.PreparationDownloadCompleted, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquired, Episode: first, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationAcquired, Episode: shared, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork, SharedAcquisition: true},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: first, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: first, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: first, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: shared, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: shared, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: shared, Operation: applicationdevice.ProcessingNormalizeMP3, Err: errors.New("synthetic processing failure")},
		{Stage: applicationdevice.PreparationAcquisitionWorkerCompleted, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: shared, Err: errors.New("synthetic processing failure")},
	}
	for _, event := range events {
		progressState.HandlePreparation(event, nil)
	}

	progressState.HandleFile(applicationdevice.FileProgress{Phase: "copy", Batch: 1, Total: 1})
	progressState.HandleFile(applicationdevice.FileProgress{Phase: "copy", Batch: 1, Started: true, Total: 1, Relative: "Podcasts/news/first.mp3", TotalBytes: 512})
	progressState.HandleFile(applicationdevice.FileProgress{Phase: "copy", Batch: 1, Completed: 1, Total: 1, Relative: "Podcasts/news/first.mp3", Bytes: 512, TotalBytes: 512})
	progressState.HandleFile(applicationdevice.FileProgress{Phase: "playlist", Batch: 1, Total: 1})
	progressState.HandleFile(applicationdevice.FileProgress{Phase: "playlist", Batch: 1, Completed: 1, Total: 1, Relative: "Playlists/News.m3u8"})
	progressState.HandleFile(applicationdevice.FileProgress{Phase: "delete", Batch: 1, Total: 1})
	progressState.HandleFile(applicationdevice.FileProgress{Phase: "delete", Batch: 1, Completed: 1, Total: 1, Relative: "Podcasts/news/obsolete.mp3"})

	progressState.AddWarning("Episode unavailable: Deep ocean: synthetic processing failure")
	progressState.CompleteSyncResult(applicationdevice.EpisodeSyncResult{
		Selected: 2, Prepared: 1, Downloaded: 1, Transferred: 1, Skipped: 1,
		Failures: []applicationdevice.EpisodeFailure{{
			Episode: shared, Err: errors.New("synthetic processing failure"),
		}},
	})
	progressState.SetDeviceStateState("saving")
	progressState.SetDeviceStateState("saved")
	progressState.SetStage("Requesting Rockbox TagCache update")
	progressState.SetTagCacheState("requesting")
	progressState.SetTagCacheState("requested")
	view := renderUpdateProgress(progressState.Snapshot(), 120, 24, ">", progress.New(), false, false)
	progressState.Finish(partialCompletion(errors.New("one episode unavailable")))

	snapshot := progressState.Snapshot()
	if snapshot.ReadyNetwork != 1 || snapshot.EpisodesSkipped != 1 ||
		snapshot.NetworkDownloaded != 1 || snapshot.SharedMediaReuse != 1 ||
		snapshot.ProcessingEpisodesComplete != 1 || snapshot.ProcessingOperationsDone != 1 ||
		snapshot.ProcessingOperationsFailed != 1 || snapshot.CopiesCompleted != 1 ||
		snapshot.CopiesTotal != 1 || snapshot.DeviceBytesCopied != 512 {
		t.Fatalf("sync progress accounting = %+v", snapshot)
	}
	if !strings.Contains(view, "podsync | Syncing HANSPOD") {
		t.Fatalf("sync header is missing or update-specific:\n%s", view)
	}
	summary := renderFinalUpdateSummary(snapshot, false)
	for _, want := range []string{
		"Sync completed with warnings",
		"2 selected | 2 compared",
		"1 episode total",
		"network downloads 1 operation",
		"shared media reused for 1 episode",
		"1 episode | 1 operation | 1 operation failed",
		"1/1 file, 512 B",
		"1/1 written",
		"1/1",
		"Rockbox TagCache",
		"Diagnostic log",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("sync summary omits %q:\n%s", want, summary)
		}
	}
	for _, irrelevant := range []string{"Feeds", "Verified files", "Refresh", "Verify"} {
		if strings.Contains(summary, irrelevant) {
			t.Errorf("standalone sync summary contains irrelevant %q:\n%s", irrelevant, summary)
		}
	}
	phaseNames := make([]string, len(snapshot.CompletedPhases))
	for index, phase := range snapshot.CompletedPhases {
		phaseNames[index] = phase.Name
	}
	for _, want := range []string{
		"Device and configuration",
		"Select episodes and playlists",
		"Compare selected episodes",
		"Acquire and prepare media",
		"Transfer media",
		"Update playlists",
		"Reconcile managed files",
		"Persist device state",
		"Rockbox TagCache",
	} {
		if !slicesContains(phaseNames, want) {
			t.Errorf("sync completed phases omit %q: %v", want, phaseNames)
		}
	}
}

func TestSyncProgressSummaryUsesPreservedAndUnavailableResults(t *testing.T) {
	feedNames := map[int64]string{1: "News"}
	preserved := catalog.Episode{FeedID: 1, GUID: "preserved", Title: "Previously playable"}
	unavailable := catalog.Episode{FeedID: 1, GUID: "unavailable", Title: "Missing episode"}
	result := applicationdevice.EpisodeSyncResult{
		Selected:  2,
		Skipped:   2,
		Preserved: 1,
		Failures: []applicationdevice.EpisodeFailure{
			{Episode: preserved, Err: errors.New("HTTP 503"), Preserved: true},
			{Episode: unavailable, Err: errors.New("HTTP 404")},
		},
	}
	state := newSyncProgress(time.Now(), "/logs/sync.log")
	state.SetSelected(2)
	for _, failure := range result.Failures {
		state.HandlePreparation(applicationdevice.PreparationEvent{
			Stage:   applicationdevice.PreparationEpisodeSkipped,
			Episode: failure.Episode,
			Err:     failure.Err,
		}, feedNames)
	}
	state.AddWarning("Existing media preserved: News: Previously playable: HTTP 503")
	state.AddWarning("Episode unavailable: News: Missing episode: HTTP 404")
	state.CompleteSyncResult(result)
	state.Finish(partialCompletion(result.FailureError()))

	summary := renderFinalUpdateSummary(state.Snapshot(), false)
	for _, want := range []string{
		"Existing media preserved",
		"1 episode",
		"Episodes unavailable",
		"Existing media preserved: News: Previously playable: HTTP 503",
		"Episode unavailable: News: Missing episode: HTTP 404",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("sync summary omits %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "Episodes unavailable  2") {
		t.Fatalf("preserved media was counted as unavailable:\n%s", summary)
	}
}

func TestSyncProgressOutcomeNames(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "success", want: "Sync complete"},
		{name: "partial", err: partialCompletion(errors.New("episode unavailable")), want: "Sync completed with warnings"},
		{name: "cancelled", err: context.Canceled, want: "Sync cancelled"},
		{name: "fatal", err: errors.New("device unavailable"), want: "Sync failed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := newSyncProgress(time.Now(), "")
			state.Finish(test.err)
			summary := renderFinalUpdateSummary(state.Snapshot(), false)
			if !strings.Contains(summary, test.want) || strings.Contains(summary, "Update ") {
				t.Fatalf("sync outcome summary does not distinguish sync from update:\n%s", summary)
			}
		})
	}
}

func TestSyncSummaryOmitsSelectionAndTagCacheBeforeThoseStagesRun(t *testing.T) {
	progressState := newSyncProgress(time.Now(), "/logs/sync.log")
	progressState.SetTagCacheState("not configured")
	progressState.Finish(errors.New("device unavailable"))

	summary := renderFinalUpdateSummary(progressState.Snapshot(), false)
	for _, absent := range []string{"Episodes", "Rockbox TagCache", "Refresh", "Verify", "Transferred files"} {
		if strings.Contains(summary, absent) {
			t.Errorf("early sync failure summary includes stage %q that did not occur:\n%s", absent, summary)
		}
	}
}

func TestSyncTransferSummaryRequiresEvaluatedTransferRequirements(t *testing.T) {
	state := newSyncProgress(time.Now(), "")
	state.SetSelected(1)
	state.HandlePreparation(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationCompared,
		Total:   1,
		Summary: applicationdevice.PreparationSummary{OnDevice: 1},
	}, nil)
	state.CompleteSyncResult(applicationdevice.EpisodeSyncResult{
		Selected: 1, Prepared: 1, OnDevice: 1,
	})
	state.Finish(nil)

	summary := renderFinalUpdateSummary(state.Snapshot(), false)
	if !strings.Contains(summary, "Transferred files") || !strings.Contains(summary, "none required") {
		t.Fatalf("successful no-transfer sync omitted evaluated transfer conclusion:\n%s", summary)
	}
	var transferPhase string
	for _, phase := range state.Snapshot().CompletedPhases {
		if phase.Name == "Transfer media" {
			transferPhase = phase.Result
		}
	}
	if transferPhase != "none required" {
		t.Fatalf("completed transfer phase = %q, want evaluated no-transfer result", transferPhase)
	}
}

func TestRunWithSyncRendererStopsAndPrintsCancellationSummary(t *testing.T) {
	invocation, err := logging.OpenInvocationLog(logging.InvocationOptions{
		Directory: filepath.Join(t.TempDir(), "logs"),
		Command:   "sync",
		Console:   io.Discard,
		Mode:      logging.OutputFileOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	output := &bytes.Buffer{}
	progressState := newSyncProgress(time.Now(), invocation.Path())
	restoreRuntime := setCommandRuntime(invocation.Logger(), output, false, invocation, true)
	t.Cleanup(restoreRuntime)
	renderer, err := startUpdateRendererWithOutput(progressState, io.Discard)
	if err != nil {
		_ = invocation.Finish("failure", time.Second)
		t.Fatal(err)
	}
	runErr := runWithRenderer(context.Background(), progressState, renderer, invocation, invocation.FileFailure(), func(context.Context) error {
		progressState.SetSelected(0)
		return context.Canceled
	})
	if !errors.Is(runErr, context.Canceled) {
		t.Fatalf("runWithRenderer() error = %v, want cancellation", runErr)
	}
	select {
	case <-renderer.Done():
	default:
		t.Fatal("renderer remained active after cancelled sync")
	}
	if !commandPresentationSafe() {
		t.Fatal("renderer did not release terminal presentation after cancellation")
	}
	if err := invocation.Finish("cancelled", time.Second); err != nil {
		t.Fatal(err)
	}
	summary := output.String()
	if !strings.Contains(summary, "Sync cancelled") || strings.Contains(summary, "Update cancelled") {
		t.Fatalf("cancelled sync summary has incorrect command outcome:\n%s", summary)
	}
}

func slicesContains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
