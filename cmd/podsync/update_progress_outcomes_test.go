package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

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
	if snapshot.EpisodesIncomplete != 6 {
		t.Fatalf("episodes without terminal outcomes = %d, want 6", snapshot.EpisodesIncomplete)
	}
	if summary := renderFinalUpdateSummary(snapshot, false); !strings.Contains(summary, "Incomplete episodes") {
		t.Fatalf("final summary omitted incomplete episode count:\n%s", summary)
	}
}

func TestUpdateProgressCountsStartedWorkWithoutFinalOutcomesAsIncomplete(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.SetSelected(2)
	acquiring := catalog.Episode{FeedID: 1, GUID: "acquiring", Title: "Acquiring"}
	processing := catalog.Episode{FeedID: 1, GUID: "processing", Title: "Processing"}
	progress.HandlePreparation(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationAcquisitionStarted,
		Episode: acquiring,
		Action:  applicationdevice.PreparationDownload,
	}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{
		Stage:     applicationdevice.PreparationProcessingQueued,
		Episode:   processing,
		Operation: applicationdevice.ProcessingNormalizeMP3,
	}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{
		Stage:     applicationdevice.PreparationProcessingStarted,
		Episode:   processing,
		Operation: applicationdevice.ProcessingNormalizeMP3,
	}, nil)
	progress.Finish(context.Canceled)

	snapshot := progress.Snapshot()
	if snapshot.EpisodesIncomplete != 2 {
		t.Fatalf("started episodes without final outcomes = %d, want 2", snapshot.EpisodesIncomplete)
	}
	summary := renderFinalUpdateSummary(snapshot, false)
	if !strings.Contains(summary, "Incomplete episodes") || strings.Contains(summary, "Not attempted") {
		t.Fatalf("interrupted work has inaccurate episode outcome label:\n%s", summary)
	}
}

func TestUpdateAndSyncSummariesUsePreservedEpisodeResults(t *testing.T) {
	ready := catalog.Episode{FeedID: 1, GUID: "ready", Title: "Prepared"}
	preserved := catalog.Episode{FeedID: 1, GUID: "preserved", Title: "Playable"}
	unavailable := catalog.Episode{FeedID: 1, GUID: "unavailable", Title: "Missing"}
	result := applicationdevice.EpisodeSyncResult{
		Selected:  3,
		Prepared:  1,
		OnDevice:  1,
		Skipped:   2,
		Preserved: 1,
		Failures: []applicationdevice.EpisodeFailure{
			{Episode: preserved, Err: errors.New("HTTP 503"), Preserved: true},
			{Episode: unavailable, Err: errors.New("HTTP 404")},
		},
	}
	for _, test := range []struct {
		name     string
		progress *updateProgress
	}{
		{name: "update", progress: newUpdateProgress(time.Now(), "")},
		{name: "sync", progress: newSyncProgress(time.Now(), "")},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.progress.SetSelected(3)
			test.progress.HandlePreparation(applicationdevice.PreparationEvent{
				Stage:   applicationdevice.PreparationEpisodeReady,
				Episode: ready,
				Action:  applicationdevice.PreparationOnDevice,
			}, nil)
			for _, failure := range result.Failures {
				test.progress.HandlePreparation(applicationdevice.PreparationEvent{
					Stage:   applicationdevice.PreparationEpisodeSkipped,
					Episode: failure.Episode,
					Err:     failure.Err,
				}, nil)
			}
			test.progress.RecordEpisodeSyncResult(result, true)
			test.progress.CompleteSyncResult(result)
			test.progress.Finish(partialCompletion(errors.New("episode preparation failed")))

			summary := renderFinalUpdateSummary(test.progress.Snapshot(), false)
			normalizedSummary := strings.Join(strings.Fields(summary), " ")
			preservedLine, unavailableLine := "", ""
			for _, line := range strings.Split(summary, "\n") {
				line = strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(line, "Existing media preserved"):
					preservedLine = line
				case strings.HasPrefix(line, "Episodes unavailable"):
					unavailableLine = line
				}
			}
			if !strings.Contains(normalizedSummary, "2 episodes total") ||
				!strings.Contains(normalizedSummary, "preserved existing media 1 episode") ||
				!strings.HasSuffix(preservedLine, "1 episode") ||
				!strings.HasSuffix(unavailableLine, "1 episode") ||
				strings.HasSuffix(unavailableLine, "2 episodes") {
				t.Fatalf("summary did not count ready and preserved media consistently:\n%s", summary)
			}
			if strings.Contains(summary, "none required") || !strings.Contains(summary, "0/0 files") {
				t.Fatalf("failed media preparation was presented as requiring no transfer:\n%s", summary)
			}
		})
	}
}

func TestInterruptedSyncResultKeepsSkippedEpisodeUnresolved(t *testing.T) {
	progress := newSyncProgress(time.Now(), "")
	progress.SetSelected(2)
	ready := catalog.Episode{FeedID: 1, GUID: "ready", Title: "Prepared"}
	unresolved := catalog.Episode{FeedID: 1, GUID: "unresolved", Title: "Needs replacement"}
	progress.HandlePreparation(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationEpisodeReady,
		Episode: ready,
		Action:  applicationdevice.PreparationOnDevice,
	}, nil)
	progress.HandlePreparation(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationEpisodeSkipped,
		Episode: unresolved,
		Err:     errors.New("HTTP 404"),
	}, nil)
	progress.RecordEpisodeSyncResult(applicationdevice.EpisodeSyncResult{
		Selected: 2,
		Skipped:  1,
		Failures: []applicationdevice.EpisodeFailure{{Episode: unresolved, Err: errors.New("HTTP 404")}},
	}, false)
	progress.AddWarning("Episode preparation incomplete: Needs replacement: HTTP 404")
	progress.Finish(context.Canceled)

	snapshot := progress.Snapshot()
	if snapshot.EpisodeResultsReady || snapshot.EpisodesUnavailable != 0 {
		t.Fatalf("intermediate episode result was classified as final: %+v", snapshot)
	}
	summary := renderFinalUpdateSummary(snapshot, false)
	normalizedSummary := strings.Join(strings.Fields(summary), " ")
	if !strings.Contains(normalizedSummary, "Episodes unresolved 1 episode") ||
		strings.Contains(summary, "Episodes unavailable") ||
		strings.Contains(summary, "Transferred files") ||
		!strings.Contains(normalizedSummary, "Episode preparation incomplete: Needs replacement: HTTP 404") {
		t.Fatalf("interrupted episode outcome was not reported neutrally:\n%s", summary)
	}
}
