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
	first := processingTestEpisode("first", "https://shared.example/episode.mp4", "video/mp4")
	shared := processingTestEpisode("shared", "https://shared.example/episode.mp4", "video/mp4")
	independent := processingTestEpisode("independent", "https://independent.example/episode.mp4", "video/mp4")
	processingFailure := errors.New("processor failed")
	events := []applicationdevice.PreparationEvent{
		{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: shared, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: independent, Action: applicationdevice.PreparationDownload},
		// Shared acquisition reports start only for its leader.
		{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: independent, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: first, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: shared, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork, SharedAcquisition: true},
		{Stage: applicationdevice.PreparationAcquired, Episode: first, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationAcquired, Episode: shared, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork, SharedAcquisition: true},
		{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: independent, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationAcquired, Episode: independent, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: first, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: first, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: first, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: first, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: first, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: first, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork},
		// An independent acquisition worker interleaves after the leader's work.
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: independent, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: independent, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: independent, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: independent, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: independent, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: independent, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: shared, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: shared, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: shared, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: shared, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingStarted, Episode: shared, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingCompleted, Episode: shared, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork, Err: processingFailure},
		// Both acquisition workers finish before the orchestrator emits outcomes.
		{Stage: applicationdevice.PreparationAcquisitionWorkerCompleted, Episode: first, Action: applicationdevice.PreparationDownload, Err: processingFailure},
		{Stage: applicationdevice.PreparationAcquisitionWorkerCompleted, Episode: independent, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: first, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: shared, Err: processingFailure},
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: independent, Action: applicationdevice.PreparationDownload},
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
	report.Finish(nil)
	progress.Finish(nil)

	snapshot := progress.Snapshot()
	if snapshot.ProcessingEpisodesComplete != 2 ||
		snapshot.ProcessingOperationsDone != 5 ||
		snapshot.ProcessingOperationsFailed != 1 {
		t.Fatalf("update processing totals = %d episodes, %d operations done, %d failed",
			snapshot.ProcessingEpisodesComplete, snapshot.ProcessingOperationsDone, snapshot.ProcessingOperationsFailed)
	}
	if snapshot.ReadyNetwork != 2 || snapshot.EpisodesSkipped != 1 ||
		snapshot.SharedMediaReuse != 1 || snapshot.Outcome != "Update complete" {
		t.Fatalf("update episode/acquisition totals = %+v", snapshot)
	}

	for _, want := range []string{
		"Prepared episodes: 2/3",
		"Episodes unresolved: 1 episode",
		"Episodes with required processing completed: 2",
		"Processing operations completed: 5",
		"Processing operations failed: 1",
		"Shared-media reuse: 1 episode",
	} {
		if !strings.Contains(diagnostic.String(), want) {
			t.Errorf("diagnostic report missing %q:\n%s", want, diagnostic.String())
		}
	}
	rendered := renderFinalUpdateSummary(snapshot, false)
	if !strings.Contains(rendered, "Update complete") {
		t.Errorf("rendered summary missing successful batch outcome:\n%s", rendered)
	}
	wantProcessing := "2 episodes" + progressSeparator(false) + "5 operations" + progressSeparator(false) + "1 operation failed"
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

func TestProcessingCancellationStopsBeforeTerminalOutcome(t *testing.T) {
	episode := processingTestEpisode("cancelled", "https://cancel.example/episode.mp3", "audio/mpeg")
	events := []applicationdevice.PreparationEvent{
		{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: episode, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: episode, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: episode, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationAcquired, Episode: episode, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingQueued, Episode: episode, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork},
		{Stage: applicationdevice.PreparationProcessingCancelled, Episode: episode, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingNormalizeMP3, Source: deviceport.MediaSourceNetwork, Err: context.Canceled},
		{Stage: applicationdevice.PreparationAcquisitionWorkerCompleted, Episode: episode, Action: applicationdevice.PreparationDownload, Err: context.Canceled},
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
	report.Finish(context.Canceled)
	progress.Finish(context.Canceled)

	snapshot := progress.Snapshot()
	if snapshot.ProcessingEpisodesComplete != 0 || snapshot.ProcessingOperationsDone != 0 ||
		snapshot.ProcessingOperationsFailed != 0 || snapshot.EpisodesSkipped != 0 ||
		snapshot.EpisodesFailed != 0 || snapshot.EpisodesIncomplete != 1 {
		t.Fatalf("cancelled processing accounting = %+v", snapshot)
	}
	rendered := renderFinalUpdateSummary(snapshot, false)
	var incomplete string
	for _, line := range strings.Split(rendered, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Incomplete episodes") {
			incomplete = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "Incomplete episodes"))
			break
		}
	}
	if !strings.Contains(rendered, "Update cancelled") || incomplete != "1 episode" {
		t.Errorf("rendered cancellation summary is incomplete (incomplete = %q):\n%s", incomplete, rendered)
	}
	if strings.Contains(rendered, "Episodes unavailable") {
		t.Errorf("cancelled batch rendered a terminal episode outcome:\n%s", rendered)
	}
}

func TestProcessingAccountingIgnoresDuplicateTerminalOutcomes(t *testing.T) {
	ready := processingTestEpisode("duplicate-ready", "https://ready.example/episode.mp3", "audio/mpeg")
	skipped := processingTestEpisode("duplicate-skipped", "https://skipped.example/episode.mp3", "audio/mpeg")
	events := []applicationdevice.PreparationEvent{
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: ready, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationEpisodeReady, Episode: ready, Action: applicationdevice.PreparationDownload},
		{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: skipped, Err: errors.New("unavailable")},
		{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: skipped, Err: errors.New("unavailable")},
	}
	var diagnostic bytes.Buffer
	report := newSyncPreparationReport(logging.New(&diagnostic), 2, nil, false)
	progress := newUpdateProgress(time.Now(), "/logs/update.log")
	progress.SetSelected(2)
	for _, event := range events {
		report.Handle(event)
		progress.HandlePreparation(event, nil)
	}
	if report.downloadReady != 1 || report.skipped != 1 {
		t.Fatalf("diagnostic terminal counts = ready %d, skipped %d", report.downloadReady, report.skipped)
	}
	snapshot := progress.Snapshot()
	if snapshot.ReadyNetwork != 1 || snapshot.EpisodesSkipped != 1 {
		t.Fatalf("rendered terminal counts = ready %d, skipped %d", snapshot.ReadyNetwork, snapshot.EpisodesSkipped)
	}
}

func processingTestEpisode(guid, enclosureURL, enclosureType string) catalog.Episode {
	return catalog.Episode{
		FeedID: 1,
		GUID:   guid,
		Title:  guid,
		Enclosure: catalog.Enclosure{
			URL:  enclosureURL,
			Type: enclosureType,
		},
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
