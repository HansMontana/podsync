package main

import (
	"errors"
	"testing"
	"time"

	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestUpdateProgressTracksConcurrentAcquisitionAndFeedOutcomes(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "/logs/update.log")
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFetchStarted, Total: 2}, map[int64]string{1: "news", 2: "science"})
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 1}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 2}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 1, Completed: 1, Total: 2}, nil)

	first := catalog.Episode{FeedID: 1, GUID: "first", Title: "Morning report"}
	second := catalog.Episode{FeedID: 2, GUID: "second", Title: "Deep ocean"}
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationCompared, Total: 2, Summary: applicationdevice.PreparationSummary{DownloadsNeeded: 2}}, nil)
	for _, episode := range []catalog.Episode{first, second} {
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: episode}, nil)
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: episode}, nil)
	}
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadStarted, Episode: first}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadStarted, Episode: second}, nil)

	snapshot := progress.Snapshot()
	if snapshot.FeedTotal != 2 || snapshot.FeedsCompleted != 1 || snapshot.FeedFailures != 0 || len(snapshot.ActiveFeeds) != 1 || snapshot.ActiveFeeds[0].Label != "science" {
		t.Fatalf("feed state = %+v", snapshot)
	}
	if len(snapshot.ActiveDownloads) != 2 || snapshot.AcquisitionWaitingEpisodes != 0 {
		t.Fatalf("acquisition state = downloads %d, waiting episodes %d", len(snapshot.ActiveDownloads), snapshot.AcquisitionWaitingEpisodes)
	}
}

func TestUpdateProgressCountsDistinctProcessedEpisodesAndOperations(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "/logs/update.log")
	episode := catalog.Episode{FeedID: 1, GUID: "video-mp3", Title: "Video episode"}
	for _, operation := range []applicationdevice.ProcessingOperation{
		applicationdevice.ProcessingExtractAudio,
		applicationdevice.ProcessingNormalizeMP3,
	} {
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingQueued, Episode: episode, Operation: operation}, nil)
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingStarted, Episode: episode, Operation: operation}, nil)
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingCompleted, Episode: episode, Operation: operation}, nil)
	}
	ready := applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: episode, Action: applicationdevice.PreparationDownload}
	progress.HandlePreparation(ready, nil)
	progress.HandlePreparation(ready, nil)
	progress.Finish(partialCompletion(errors.New("one feed failed")))

	snapshot := progress.Snapshot()
	if snapshot.ProcessingEpisodesComplete != 1 || snapshot.ProcessingOperationsDone != 2 || snapshot.ProcessingOperationsFailed != 0 {
		t.Fatalf("processing totals = %d episodes, %d operations, %d failed", snapshot.ProcessingEpisodesComplete, snapshot.ProcessingOperationsDone, snapshot.ProcessingOperationsFailed)
	}
	if snapshot.ReadyNetwork != 1 || snapshot.Outcome != "Update completed with warnings" || snapshot.LogPath != "/logs/update.log" {
		t.Fatalf("final snapshot = %+v", snapshot)
	}
}

func TestUpdateProgressRecordsProcessingFailureWithoutCountingEpisode(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "/logs/update.log")
	episode := catalog.Episode{FeedID: 1, GUID: "bad-video", Title: "Broken video"}
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingQueued, Episode: episode, Operation: applicationdevice.ProcessingExtractAudio}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingStarted, Episode: episode, Operation: applicationdevice.ProcessingExtractAudio}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingCompleted, Episode: episode, Operation: applicationdevice.ProcessingExtractAudio, Err: errors.New("ffmpeg failed")}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: episode, Err: errors.New("ffmpeg failed")}, nil)
	progress.Finish(errors.New("sync failed"))

	snapshot := progress.Snapshot()
	if snapshot.ProcessingEpisodesComplete != 0 || snapshot.ProcessingOperationsDone != 0 || snapshot.ProcessingOperationsFailed != 1 || snapshot.EpisodesSkipped != 1 {
		t.Fatalf("processing failure totals = episodes %d, operations %d/%d, skipped %d", snapshot.ProcessingEpisodesComplete, snapshot.ProcessingOperationsDone, snapshot.ProcessingOperationsFailed, snapshot.EpisodesSkipped)
	}
	if snapshot.Warnings == 0 || len(snapshot.WarningExamples) == 0 {
		t.Fatalf("processing failure warning missing: %+v", snapshot)
	}
}
