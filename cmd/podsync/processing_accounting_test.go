package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestProcessingAccountingMatchesProgressConsumers(t *testing.T) {
	first := catalog.Episode{FeedID: 1, GUID: "first", Title: "First"}
	shared := catalog.Episode{FeedID: 1, GUID: "shared", Title: "Shared"}
	independent := catalog.Episode{FeedID: 1, GUID: "independent", Title: "Independent"}
	cancelled := catalog.Episode{FeedID: 1, GUID: "cancelled", Title: "Cancelled"}
	processingFailure := errors.New("processor failed")
	events := []applicationdevice.PreparationEvent{
		{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: first},
		{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: shared},
		{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: independent},
		{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: first, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: shared, Source: deviceport.MediaSourceNetwork, SharedAcquisition: true},
		{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: independent, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationAcquired, Episode: first, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationAcquired, Episode: shared, Source: deviceport.MediaSourceNetwork, SharedAcquisition: true},
		{Stage: applicationdevice.PreparationAcquired, Episode: independent, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: first, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: first, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: first, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: independent, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: independent, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: independent, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: independent, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: first, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: first, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: first, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: shared, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: shared, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: shared, Operation: applicationdevice.ProcessingNormalizeMP3, Err: processingFailure},
		{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: shared, Err: processingFailure},
		{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: shared, Err: processingFailure},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: cancelled, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingCancelled, Episode: cancelled, Operation: applicationdevice.ProcessingNormalizeMP3, Err: context.Canceled},
		{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: cancelled, Err: context.Canceled},
	}

	var diagnostic bytes.Buffer
	report := newSyncPreparationReport(logging.New(&diagnostic), 4, nil, false)
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCompared,
		Total: 4,
		Summary: applicationdevice.PreparationSummary{
			DownloadsNeeded: 4,
		},
	})
	progress := newUpdateProgress(time.Now(), "/logs/update.log")
	progress.SetSelected(4)
	for _, event := range events {
		report.Handle(event)
		progress.HandlePreparation(event, nil)
	}
	report.Finish(context.Canceled)
	progress.Finish(context.Canceled)

	snapshot := progress.Snapshot()
	if snapshot.ProcessingEpisodesComplete != 2 ||
		snapshot.ProcessingOperationsDone != 3 ||
		snapshot.ProcessingOperationsFailed != 1 {
		t.Fatalf("update processing totals = %d episodes, %d operations done, %d failed",
			snapshot.ProcessingEpisodesComplete, snapshot.ProcessingOperationsDone, snapshot.ProcessingOperationsFailed)
	}
	if snapshot.ReadyNetwork != 2 || snapshot.EpisodesSkipped != 2 || snapshot.EpisodesNotAttempted != 0 ||
		snapshot.SharedMediaReuse != 1 || snapshot.Outcome != "Update cancelled" {
		t.Fatalf("update episode/acquisition totals = %+v", snapshot)
	}

	for _, want := range []string{
		"Prepared episodes: 2/4",
		"Skipped episodes: 2",
		"Episodes with required processing completed: 2",
		"Processing operations completed: 3",
		"Processing operations failed: 1",
		"Episodes reusing acquired media: 1",
		"Not attempted: 0",
	} {
		if !strings.Contains(diagnostic.String(), want) {
			t.Errorf("diagnostic report missing %q:\n%s", want, diagnostic.String())
		}
	}
	rendered := renderFinalUpdateSummary(snapshot, false)
	if !strings.Contains(rendered, "Update cancelled") {
		t.Errorf("rendered summary missing cancellation outcome:\n%s", rendered)
	}
	wantProcessing := "2 episodes" + progressSeparator(false) + "3 operations" + progressSeparator(false) + "1 operation failed"
	var processingSummary string
	for _, line := range strings.Split(rendered, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Processing") {
			processingSummary = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "Processing"))
			break
		}
	}
	if processingSummary != wantProcessing {
		t.Errorf("rendered processing summary missing %q:\n%s", wantProcessing, rendered)
	}
}

func TestProcessingFailureExcludesEpisodeEvenIfReadyFollows(t *testing.T) {
	t.Run("defensive synthetic sequence", func(t *testing.T) {
		// Production returns an episode-local failure as skipped; it does not emit
		// Ready afterward. Keep this synthetic sequence to exercise the guard.
		episode := catalog.Episode{FeedID: 1, GUID: "failed-then-ready", Title: "Failed then ready"}
		failure := errors.New("processor failed")
		events := []applicationdevice.PreparationEvent{
			{Stage: applicationdevice.PreparationProcessingQueued, Episode: episode, Operation: applicationdevice.ProcessingNormalizeMP3},
			{Stage: applicationdevice.PreparationProcessingCompleted, Episode: episode, Operation: applicationdevice.ProcessingNormalizeMP3, Err: failure},
			{Stage: applicationdevice.PreparationEpisodeReady, Episode: episode, Action: applicationdevice.PreparationDownload},
		}
		var diagnostic bytes.Buffer
		report := newSyncPreparationReport(logging.New(&diagnostic), 1, nil, false)
		report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationCompared, Total: 1})
		progress := newUpdateProgress(time.Now(), "/logs/update.log")
		progress.SetSelected(1)
		for _, event := range events {
			report.Handle(event)
			progress.HandlePreparation(event, nil)
		}
		report.Finish(nil)
		progress.Finish(nil)
		snapshot := progress.Snapshot()
		if len(report.processedEpisodes) != 0 {
			t.Fatalf("diagnostic processed episodes = %d, want 0", len(report.processedEpisodes))
		}
		if snapshot.ProcessingEpisodesComplete != 0 {
			t.Fatalf("rendered processed episodes = %d, want 0", snapshot.ProcessingEpisodesComplete)
		}
		if !strings.Contains(diagnostic.String(), "Episodes with required processing completed: 0") {
			t.Fatalf("diagnostic failure guard not reflected:\n%s", diagnostic.String())
		}
	})
}
