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
	second := catalog.Episode{FeedID: 1, GUID: "second", Title: "Second"}
	cancelled := catalog.Episode{FeedID: 1, GUID: "cancelled", Title: "Cancelled"}
	processingFailure := errors.New("processor failed")
	events := []applicationdevice.PreparationEvent{
		{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: first},
		{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: second},
		{Stage: applicationdevice.PreparationAcquired, Episode: first, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationAcquired, Episode: second, Source: deviceport.MediaSourceNetwork, SharedAcquisition: true},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: first, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: second, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: first, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: second, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: first, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: first, Operation: applicationdevice.ProcessingExtractAudio},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: second, Operation: applicationdevice.ProcessingExtractAudio, Err: processingFailure},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: first, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: first, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: cancelled, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationProcessingCancelled, Episode: cancelled, Operation: applicationdevice.ProcessingNormalizeMP3},
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: second, Err: processingFailure},
		{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: second, Err: processingFailure},
	}

	var diagnostic bytes.Buffer
	report := newSyncPreparationReport(logging.New(&diagnostic), 3, nil, false)
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCompared,
		Total: 3,
		Summary: applicationdevice.PreparationSummary{
			DownloadsNeeded: 3,
		},
	})
	progress := newUpdateProgress(time.Now(), "/logs/update.log")
	progress.SetSelected(3)
	for _, event := range events {
		report.Handle(event)
		progress.HandlePreparation(event, nil)
	}
	report.Finish(context.Canceled)
	progress.Finish(context.Canceled)

	snapshot := progress.Snapshot()
	if snapshot.ProcessingEpisodesComplete != 1 ||
		snapshot.ProcessingOperationsDone != 2 ||
		snapshot.ProcessingOperationsFailed != 1 {
		t.Fatalf("update processing totals = %d episodes, %d operations done, %d failed",
			snapshot.ProcessingEpisodesComplete, snapshot.ProcessingOperationsDone, snapshot.ProcessingOperationsFailed)
	}
	if snapshot.ReadyNetwork != 1 || snapshot.EpisodesSkipped != 1 || snapshot.EpisodesNotAttempted != 1 ||
		snapshot.SharedMediaReuse != 1 || snapshot.Outcome != "Update cancelled" {
		t.Fatalf("update episode/acquisition totals = %+v", snapshot)
	}

	for _, want := range []string{
		"Prepared episodes: 1/3",
		"Skipped episodes: 1",
		"Episodes with required processing completed: 1",
		"Processing operations completed: 2",
		"Processing operations failed: 1",
		"Episodes reusing acquired media: 1",
		"Not attempted: 1",
	} {
		if !strings.Contains(diagnostic.String(), want) {
			t.Errorf("diagnostic report missing %q:\n%s", want, diagnostic.String())
		}
	}
	rendered := renderFinalUpdateSummary(snapshot, false)
	for _, want := range []string{"Update cancelled", "1 episode", "2 operations", "1 operation failed"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered summary missing %q:\n%s", want, rendered)
		}
	}
}
