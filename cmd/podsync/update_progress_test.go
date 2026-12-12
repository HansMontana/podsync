package main

import (
	"errors"
	"strings"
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
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparisonItemStarted, Episode: first, Total: 2}, map[int64]string{1: "news"})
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
	if snapshot.CurrentComparison != "news: Morning report" {
		t.Fatalf("current comparison episode = %q", snapshot.CurrentComparison)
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

func TestUpdateProgressTracksMeasuredNetworkAndDeviceBytes(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "/logs/update.log")
	episode := catalog.Episode{FeedID: 1, GUID: "bytes", Title: "Large episode"}
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadStarted, Episode: episode}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadProgress, Episode: episode, Bytes: 512, TotalBytes: 4096}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadProgress, Episode: episode, Bytes: 2048, TotalBytes: 4096}, nil)

	progress.HandleFile(applicationdevice.FileProgress{Phase: "copy", Total: 1})
	progress.HandleFile(applicationdevice.FileProgress{Phase: "copy", Started: true, Total: 1, Relative: "Podcasts/news/large.mp3", TotalBytes: 8192})
	progress.HandleFile(applicationdevice.FileProgress{Phase: "copy", Total: 1, Relative: "Podcasts/news/large.mp3", Bytes: 4096, TotalBytes: 8192})

	snapshot := progress.Snapshot()
	if snapshot.NetworkBytesReceived != 2048 || len(snapshot.ActiveDownloads) != 1 || snapshot.ActiveDownloads[0].Bytes != 2048 || snapshot.ActiveDownloads[0].TotalBytes != 4096 {
		t.Fatalf("network byte progress = total %d, active %+v", snapshot.NetworkBytesReceived, snapshot.ActiveDownloads)
	}
	if snapshot.CurrentCopy != "Podcasts/news/large.mp3" || snapshot.CurrentFileBytes != 4096 || snapshot.CurrentFileTotalBytes != 8192 || !snapshot.CurrentFileActive {
		t.Fatalf("current copy byte progress = %+v", snapshot)
	}

	progress.HandleFile(applicationdevice.FileProgress{Phase: "copy", Total: 1, Completed: 1, Relative: "Podcasts/news/large.mp3", Bytes: 8192, TotalBytes: 8192})
	snapshot = progress.Snapshot()
	if snapshot.CopiesCompleted != 1 || snapshot.DeviceBytesCopied != 8192 || snapshot.CurrentFileActive {
		t.Fatalf("completed copy progress = %+v", snapshot)
	}
}

func TestUpdateProgressWarningsRedactURLsBeforeDisplayingThem(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "/logs/update.log")
	progress.AddWarning("fetch failed: https://reader:password@example.com/audio?token=secret#fragment")
	snapshot := progress.Snapshot()
	if len(snapshot.WarningExamples) != 1 {
		t.Fatalf("warning examples = %+v, want one", snapshot.WarningExamples)
	}
	for _, secret := range []string{"password", "token=secret", "fragment"} {
		if strings.Contains(snapshot.WarningExamples[0], secret) {
			t.Errorf("progress warning retained %q: %q", secret, snapshot.WarningExamples[0])
		}
	}
}

func TestUpdateProgressShowsFFprobeAndFFmpegAsTheActiveProcessingStage(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "/logs/update.log")
	episode := catalog.Episode{FeedID: 1, GUID: "video", Title: "Video episode"}
	progress.HandlePreparation(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationProcessingQueued, Episode: episode,
		Operation: applicationdevice.ProcessingExtractAudio,
	}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationProcessingStarted, Episode: episode,
		Operation: applicationdevice.ProcessingExtractAudio,
	}, nil)
	for _, detail := range []string{"FFprobe audio validation", "FFmpeg MP3 encoding"} {
		progress.HandlePreparation(applicationdevice.PreparationEvent{
			Stage: applicationdevice.PreparationProcessingDetail, Episode: episode,
			Operation: applicationdevice.ProcessingExtractAudio, Detail: detail, DetailStarted: true,
		}, nil)
		snapshot := progress.Snapshot()
		if len(snapshot.ActiveProcessing) != 1 || snapshot.ActiveProcessing[0].Operation != detail {
			t.Fatalf("active processing details = %+v, want %q", snapshot.ActiveProcessing, detail)
		}
		progress.HandlePreparation(applicationdevice.PreparationEvent{
			Stage: applicationdevice.PreparationProcessingDetail, Episode: episode,
			Operation: applicationdevice.ProcessingExtractAudio, Detail: detail,
		}, nil)
	}
	if got := progress.Snapshot().ActiveProcessing[0].Operation; got != string(applicationdevice.ProcessingExtractAudio) {
		t.Fatalf("processing operation after sub-stages = %q, want extraction", got)
	}
}
