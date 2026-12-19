package main

import (
	"context"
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
	activeFeeds := 0
	var activeFeed string
	for _, task := range snapshot.ActiveFeeds {
		if task.ID != "" {
			activeFeeds++
			activeFeed = task.Label
		}
	}
	if snapshot.FeedTotal != 2 || snapshot.FeedsCompleted != 1 || snapshot.FeedFailures != 0 || activeFeeds != 1 || activeFeed != "science" {
		t.Fatalf("feed state = %+v", snapshot)
	}
	if snapshot.CurrentComparison != "news: Morning report" {
		t.Fatalf("current comparison episode = %q", snapshot.CurrentComparison)
	}
	if len(snapshot.ActiveDownloads) != 2 || snapshot.AcquisitionWaitingEpisodes != 0 {
		t.Fatalf("acquisition state = downloads %d, waiting episodes %d", len(snapshot.ActiveDownloads), snapshot.AcquisitionWaitingEpisodes)
	}
}

func TestStageTransitionsDoNotClaimSuccessfulCompletion(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.SetStage("Discovering device")
	progress.SetStage("Loading device configuration")
	if got := len(progress.Snapshot().CompletedPhases); got != 0 {
		t.Fatalf("stage transitions recorded %d successful phases, want none", got)
	}
	progress.CompletePhase("Device and configuration", "Ready", 0)
	phases := progress.Snapshot().CompletedPhases
	if len(phases) != 1 || phases[0].Name != "Device and configuration" || phases[0].Result != "Ready" {
		t.Fatalf("explicit completed phase = %+v", phases)
	}
}

func TestFormatCountUnit(t *testing.T) {
	for _, test := range []struct {
		count int
		want  string
	}{
		{count: 0, want: "0 episodes"},
		{count: 1, want: "1 episode"},
		{count: 2, want: "2 episodes"},
	} {
		if got := formatCountUnit(test.count, "episode", "episodes"); got != test.want {
			t.Errorf("formatCountUnit(%d) = %q, want %q", test.count, got, test.want)
		}
	}
}

func TestUpdateProgressRecordsDeviceReadinessOnceAcrossRepeatedOpenAndFailure(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.SetDeviceConfigReady()
	progress.SetDeviceConfigReady()
	progress.Finish(errors.New("sync failed"))

	snapshot := progress.Snapshot()
	readinessCompletions := 0
	for _, phase := range snapshot.CompletedPhases {
		if phase.Name == "Device and configuration" {
			readinessCompletions++
		}
	}
	if readinessCompletions != 1 {
		t.Fatalf("device readiness completions = %d, want 1: %+v", readinessCompletions, snapshot.CompletedPhases)
	}
	if snapshot.Outcome != "Update failed" {
		t.Fatalf("outcome after sync failure = %q, want Update failed", snapshot.Outcome)
	}
}

func TestCompleteSyncResultFormatsSingularAndPluralCounts(t *testing.T) {
	for _, test := range []struct {
		name        string
		count       int
		total       int
		episodeUnit string
		fileUnit    string
	}{
		{name: "singular", count: 1, total: 1, episodeUnit: "episode", fileUnit: "file"},
		{name: "plural", count: 2, total: 2, episodeUnit: "episodes", fileUnit: "files"},
	} {
		t.Run(test.name, func(t *testing.T) {
			progress := newUpdateProgress(time.Now(), "")
			progress.snapshot.ReadyNetwork = test.count
			progress.snapshot.CopiesCompleted = test.count
			progress.snapshot.CopiesTotal = test.total
			progress.snapshot.DeviceBytesCopied = 512
			progress.snapshot.DeletesCompleted = test.count
			progress.snapshot.DeletesTotal = test.count
			progress.CompleteSyncResult(applicationdevice.EpisodeSyncResult{})

			results := make(map[string]string)
			for _, phase := range progress.Snapshot().CompletedPhases {
				results[phase.Name] = phase.Result
			}
			count := formatCount(test.count)
			want := map[string]string{
				"Acquire and prepare media": count + " " + test.episodeUnit + " prepared",
				"Transfer media":            count + "/" + formatCount(test.total) + " " + test.fileUnit + ", " + formatBytes(512),
				"Reconcile managed files":   count + " " + test.fileUnit + " removed",
			}
			for phase, result := range want {
				if results[phase] != result {
					t.Errorf("%s result = %q, want %q", phase, results[phase], result)
				}
			}
			if rendered := renderFinalUpdateSummary(progress.Snapshot(), false); !strings.Contains(rendered, want["Transfer media"]) {
				t.Errorf("final summary does not contain planned/completed transfer result %q: %s", want["Transfer media"], rendered)
			}
		})
	}
}

func TestTransferSummaryReportsZeroAndPartialCopies(t *testing.T) {
	for _, test := range []struct {
		name      string
		completed int
		total     int
		bytes     int64
		want      string
	}{
		{name: "no copies planned", want: "none required"},
		{name: "planned but none completed", total: 3, want: "0/3 files, " + formatBytes(0)},
		{name: "partial copies", completed: 1, total: 3, bytes: 128 * 1024, want: "1/3 files, " + formatBytes(128*1024)},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := formatTransferSummary(test.completed, test.total, test.bytes)
			if got != test.want {
				t.Fatalf("formatTransferSummary() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestUpdateProgressReusesStableFeedAndAcquisitionSlots(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFetchStarted, Total: 5}, nil)
	for id := int64(1); id <= 4; id++ {
		progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: id, FeedName: formatCount(int(id))}, nil)
	}
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 2, Completed: 1, Total: 5}, nil)
	completedFeeds := progress.Snapshot().CompletedFeeds
	if len(completedFeeds) != 1 || completedFeeds[0].Label != "2" || completedFeeds[0].Slot != 1 {
		t.Fatalf("completed feed slot was not retained while other requests run: %+v", completedFeeds)
	}
	var completedFeedRow *updateProgressRow
	for _, row := range updateProgressRows(progress.Snapshot()) {
		if row.phase == "Feed" && row.label == "2" {
			completedFeedRow = &row
			break
		}
	}
	if completedFeedRow == nil || completedFeedRow.state != updateRowComplete || completedFeedRow.count != "fetch/parse complete" {
		t.Fatalf("completed feed row = %+v, want a visible completed result", completedFeedRow)
	}
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 5, FeedName: "5"}, nil)
	feedSnapshot := progress.Snapshot()
	if len(feedSnapshot.CompletedFeeds) != 0 {
		t.Fatalf("reused feed slot still contains completed task: %+v", feedSnapshot.CompletedFeeds)
	}
	for index, want := range []string{"1", "5", "3", "4"} {
		if got := feedSnapshot.ActiveFeeds[index].Label; got != want {
			t.Errorf("feed slot %d = %q, want %q; tasks: %+v", index, got, want, feedSnapshot.ActiveFeeds)
		}
	}
	for completed, id := range []int64{1, 3, 4, 5} {
		progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: id, Completed: completed + 2, Total: 5}, nil)
	}
	finishedFeeds := progress.Snapshot()
	if len(finishedFeeds.CompletedFeeds) != 0 || len(finishedFeeds.ActiveFeeds) != 0 {
		t.Fatalf("feed worker rows remain after all refreshes complete: active=%+v completed=%+v", finishedFeeds.ActiveFeeds, finishedFeeds.CompletedFeeds)
	}
	for _, row := range updateProgressRows(finishedFeeds) {
		if row.phase == "Feed" {
			t.Fatalf("individual feed row remained after aggregate fetch completed: %+v", row)
		}
	}

	episodes := make([]catalog.Episode, 6)
	for index := range episodes {
		episodes[index] = catalog.Episode{FeedID: 1, GUID: formatCount(index + 1), Title: formatCount(index + 1)}
	}
	for _, episode := range episodes[:4] {
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: episode}, nil)
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadStarted, Episode: episode}, nil)
	}
	for _, index := range []int{1, 2} {
		episode := episodes[index]
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadProgress, Episode: episode, Bytes: 5, TotalBytes: 5}, nil)
	}
	for _, index := range []int{1, 2} {
		episode := episodes[index]
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadCompleted, Episode: episode}, nil)
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: episode}, nil)
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionWorkerCompleted, Episode: episode}, nil)
	}
	completedAcquisitions := progress.Snapshot().CompletedAcquisitions
	completedRows, _ := acquisitionProgressRows(progress.Snapshot())
	for _, want := range []string{"2", "3"} {
		found := false
		for _, row := range completedRows {
			if row.label == want && row.state == updateRowComplete && row.hasProgress && row.fraction == 1 {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("completed acquisition %s is not retained at 100%%: rows=%+v tasks=%+v", want, completedRows, completedAcquisitions)
		}
	}
	for _, episode := range episodes[4:] {
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: episode}, nil)
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadStarted, Episode: episode}, nil)
	}
	if got := len(progress.Snapshot().CompletedAcquisitions); got != 0 {
		t.Fatalf("reused acquisition slots still contain completed workers: %+v", progress.Snapshot().CompletedAcquisitions)
	}
	rows, _ := acquisitionProgressRows(progress.Snapshot())
	for index, want := range []string{"1", "5", "6", "4"} {
		if got := rows[index].label; got != want {
			t.Errorf("acquisition slot %d = %q, want %q; rows: %+v", index, got, want, rows)
		}
	}

	episode := episodes[0]
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadCompleted, Episode: episode}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: episode}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingQueued, Episode: episode, Operation: applicationdevice.ProcessingExtractAudio}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingStarted, Episode: episode, Operation: applicationdevice.ProcessingExtractAudio}, nil)
	processingRows, renderedProcessing := acquisitionProgressRows(progress.Snapshot())
	if processingRows[0].phase != "Extract" || processingRows[0].label != "1" || len(renderedProcessing) != 1 {
		t.Fatalf("processing did not retain its acquisition worker slot: rows=%+v processing=%v", processingRows, renderedProcessing)
	}
}

func TestCompletedAcquisitionRowsRemainUntilAllEpisodeWorkersFinish(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.SetSelected(2)
	episodes := []catalog.Episode{
		{FeedID: 1, GUID: "first", Title: "First"},
		{FeedID: 1, GUID: "second", Title: "Second"},
	}
	for _, episode := range episodes {
		progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: episode}, nil)
	}
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionWorkerCompleted, Episode: episodes[0]}, nil)
	if got := len(progress.Snapshot().CompletedAcquisitions); got != 1 {
		t.Fatalf("early completed worker rows = %d, want one while the other worker runs", got)
	}
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: episodes[0]}, nil)
	if got := len(progress.Snapshot().CompletedAcquisitions); got != 1 {
		t.Fatalf("completed worker rows after first episode = %d, want the other worker still represented", got)
	}
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionWorkerCompleted, Episode: episodes[1]}, nil)
	if got := len(progress.Snapshot().CompletedAcquisitions); got != 0 {
		t.Fatalf("completed worker rows after all acquisition workers = %d, want cleared", got)
	}
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: episodes[1], Err: errors.New("synthetic unavailable episode")}, nil)
	if got := len(progress.Snapshot().CompletedAcquisitions); got != 0 {
		t.Fatalf("completed worker rows after all episode outcomes = %d, want cleared", got)
	}
}

func TestFailedAcquisitionWorkerIsRetainedWithoutClaimingFullProgress(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.SetSelected(2)
	episode := catalog.Episode{FeedID: 1, GUID: "failed", Title: "Failed download"}
	otherEpisode := catalog.Episode{FeedID: 1, GUID: "active", Title: "Still downloading"}
	failure := errors.New("connection reset")
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: episode}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: otherEpisode}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadProgress, Episode: episode, Bytes: 5, TotalBytes: 10}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadCompleted, Episode: episode, Err: failure}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: episode, Err: failure}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionWorkerCompleted, Episode: episode, Err: failure}, nil)

	rows, _ := acquisitionProgressRows(progress.Snapshot())
	for _, row := range rows {
		if row.label == episode.Title {
			if row.state != updateRowWarning || row.hasProgress || row.count != "warning" {
				t.Fatalf("failed worker row = %+v, want warning without a full progress bar", row)
			}
			return
		}
	}
	t.Fatalf("failed worker row missing while other acquisition is active: %+v", rows)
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

func TestUpdateProgressDistinguishesCancellationFromFatalFailure(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.Finish(context.Canceled)
	snapshot := progress.Snapshot()
	if snapshot.Outcome != "Update cancelled" || commandExitCode(context.Canceled) != 1 {
		t.Fatalf("cancelled update outcome/exit = %q/%d", snapshot.Outcome, commandExitCode(context.Canceled))
	}
}

func TestUpdateProgressReportsSelectedEpisodesWithoutTerminalOutcome(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.SetSelected(10)
	for index, stage := range []applicationdevice.PreparationStage{
		applicationdevice.PreparationEpisodeReady,
		applicationdevice.PreparationEpisodeSkipped,
		applicationdevice.PreparationEpisodeFailed,
		applicationdevice.PreparationEpisodeReady,
	} {
		progress.HandlePreparation(applicationdevice.PreparationEvent{
			Stage: stage, Episode: catalog.Episode{FeedID: 1, GUID: formatCount(index)},
			Action: applicationdevice.PreparationOnDevice,
		}, nil)
	}
	progress.Finish(errors.New("preparation interrupted"))

	snapshot := progress.Snapshot()
	if snapshot.EpisodesNotAttempted != 6 {
		t.Fatalf("episodes without terminal outcomes = %d, want 6", snapshot.EpisodesNotAttempted)
	}
	if summary := renderFinalUpdateSummary(snapshot, false); !strings.Contains(summary, "Not attempted") {
		t.Fatalf("final summary omitted not-attempted episode count:\n%s", summary)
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

func TestCompletedOperationElapsedTimesStayFrozen(t *testing.T) {
	started := time.Now().Add(-40 * time.Millisecond)
	completed := started.Add(25 * time.Millisecond)
	feedElapsed := elapsedSince(started, completed)
	time.Sleep(20 * time.Millisecond)
	if got := elapsedSince(started, completed); got != feedElapsed || got != 25*time.Millisecond {
		t.Fatalf("completed feed elapsed time = %s then %s, want frozen 25ms", feedElapsed, got)
	}

	progress := newUpdateProgress(time.Now(), "")
	progress.HandleFile(applicationdevice.FileProgress{Phase: "copy", Total: 1})
	progress.HandleFile(applicationdevice.FileProgress{Phase: "copy", Started: true, Total: 1, Relative: "Podcasts/news/frozen.mp3"})
	progress.HandleFile(applicationdevice.FileProgress{Phase: "copy", Total: 1, Completed: 1, Relative: "Podcasts/news/frozen.mp3"})
	snapshot := progress.Snapshot()
	first := phaseElapsed(snapshot, "copy")
	time.Sleep(20 * time.Millisecond)
	if got := phaseElapsed(progress.Snapshot(), "copy"); got != first {
		t.Fatalf("completed copy phase elapsed time changed from %s to %s", first, got)
	}
	if snapshot.CurrentFileCompletedAt.IsZero() || snapshot.CurrentPhaseCompletedAt.IsZero() {
		t.Fatalf("completed copy timestamps were not captured: %+v", snapshot)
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
