package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestUpdateProgressHidesCompletedBatchRowsWhenNextBatchStarts(t *testing.T) {
	state := newUpdateProgress(time.Now(), "")
	state.snapshot.DeviceReady = true
	state.snapshot.DeviceConfigReady = true
	state.snapshot.PlaybackReady = true
	state.SetSelected(2)
	var renderedStates []string
	render := func() string {
		view := renderUpdateProgress(state.Snapshot(), 120, 30, ">", progress.New(), false, false)
		renderedStates = append(renderedStates, view)
		return view
	}
	handlePreparation := func(event applicationdevice.PreparationEvent) string {
		state.HandlePreparation(event, nil)
		return render()
	}
	prepareEpisode := func(episode catalog.Episode, bytes int64) string {
		for _, event := range []applicationdevice.PreparationEvent{
			{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: episode, Action: applicationdevice.PreparationDownload},
			{Stage: applicationdevice.PreparationDownloadStarted, Episode: episode, Action: applicationdevice.PreparationDownload},
			{Stage: applicationdevice.PreparationDownloadProgress, Episode: episode, Action: applicationdevice.PreparationDownload, Bytes: bytes, TotalBytes: bytes},
			{Stage: applicationdevice.PreparationDownloadCompleted, Episode: episode, Action: applicationdevice.PreparationDownload},
			{Stage: applicationdevice.PreparationAcquisitionCompleted, Episode: episode, Action: applicationdevice.PreparationDownload},
			{Stage: applicationdevice.PreparationProcessingQueued, Episode: episode, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio},
			{Stage: applicationdevice.PreparationProcessingStarted, Episode: episode, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio},
		} {
			view := handlePreparation(event)
			if event.Stage == applicationdevice.PreparationDownloadProgress && !strings.Contains(view, episode.Title) {
				t.Fatalf("active download for %q is not visible:\n%s", episode.Title, view)
			}
		}
		view := render()
		if !strings.Contains(view, episode.Title) {
			t.Fatalf("active preparation for %q is not visible:\n%s", episode.Title, view)
		}
		for _, event := range []applicationdevice.PreparationEvent{
			{Stage: applicationdevice.PreparationProcessingCompleted, Episode: episode, Action: applicationdevice.PreparationDownload, Operation: applicationdevice.ProcessingExtractAudio},
			{Stage: applicationdevice.PreparationAcquisitionWorkerCompleted, Episode: episode, Action: applicationdevice.PreparationDownload},
			{Stage: applicationdevice.PreparationEpisodeReady, Episode: episode, Action: applicationdevice.PreparationDownload},
		} {
			handlePreparation(event)
		}
		return view
	}
	transferEpisode := func(batch int, relative string, bytes int64) string {
		state.HandleFile(applicationdevice.FileProgress{Phase: "copy", Batch: batch, Total: 1})
		state.HandleFile(applicationdevice.FileProgress{Phase: "copy", Batch: batch, Started: true, Total: 1, Relative: relative, TotalBytes: bytes})
		state.HandleFile(applicationdevice.FileProgress{Phase: "copy", Batch: batch, Completed: 1, Total: 1, Relative: relative, Bytes: bytes, TotalBytes: bytes})
		return render()
	}

	first := catalog.Episode{FeedID: 1, GUID: "batch-one", Title: "Batch one episode"}
	handlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: first})
	prepareEpisode(first, 100)
	firstTransfer := transferEpisode(1, "Podcasts/news/batch-one.mp3", 100)
	if !strings.Contains(firstTransfer, "Batch 1") || !strings.Contains(firstTransfer, "batch-one.mp3") {
		t.Fatalf("completed first-batch transfer is not visible before advancing:\n%s", firstTransfer)
	}
	if phases := state.Snapshot().CompletedPhases; len(phases) != 0 {
		t.Fatalf("individual batch completion was added to permanent phase output: %+v", phases)
	}

	second := catalog.Episode{FeedID: 1, GUID: "batch-two", Title: "Batch two episode"}
	transition := handlePreparation(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: second})
	if strings.Contains(transition, "Batch 1") || strings.Contains(transition, "batch-one.mp3") || strings.Contains(transition, first.Title) {
		t.Fatalf("completed first-batch rows remained after the next batch was queued:\n%s", transition)
	}
	if !strings.Contains(transition, "Preparing media") {
		t.Fatalf("next batch did not replace the completed transfer stage:\n%s", transition)
	}
	transitionIndex := len(renderedStates) - 1
	transitionSnapshot := state.Snapshot()
	if transitionSnapshot.ReadyNetwork != 1 || transitionSnapshot.NetworkDownloaded != 1 || transitionSnapshot.ProcessingOperationsDone != 1 || transitionSnapshot.ProcessingEpisodesComplete != 1 || transitionSnapshot.CopiesCompleted != 1 || transitionSnapshot.CopiesTotal != 1 || transitionSnapshot.NetworkBytesReceived != 100 || transitionSnapshot.DeviceBytesCopied != 100 {
		t.Fatalf("cumulative progress was not retained at the batch transition: %+v", transitionSnapshot)
	}
	secondPreparation := prepareEpisode(second, 200)
	if strings.Contains(secondPreparation, "Batch 1") || strings.Contains(secondPreparation, "batch-one.mp3") || !strings.Contains(secondPreparation, second.Title) {
		t.Fatalf("live view does not show only the active batch's preparation:\n%s", secondPreparation)
	}

	secondTransfer := transferEpisode(2, "Podcasts/news/batch-two.mp3", 200)
	if strings.Contains(secondTransfer, "Batch 1") || strings.Contains(secondTransfer, "batch-one.mp3") || !strings.Contains(secondTransfer, "Batch 2") {
		t.Fatalf("second-batch transfer view contains stale first-batch rows:\n%s", secondTransfer)
	}

	state.CompleteSyncResult(applicationdevice.EpisodeSyncResult{})
	state.Finish(nil)
	snapshot := state.Snapshot()
	if snapshot.ReadyNetwork != 2 || snapshot.NetworkDownloaded != 2 || snapshot.ProcessingOperationsDone != 2 || snapshot.ProcessingEpisodesComplete != 2 || snapshot.CopiesCompleted != 2 || snapshot.CopiesTotal != 2 || snapshot.NetworkBytesReceived != 300 || snapshot.DeviceBytesCopied != 300 {
		t.Fatalf("final cumulative progress is inaccurate: %+v", snapshot)
	}
	for _, view := range renderedStates[transitionIndex:] {
		if strings.Contains(view, "Batch 1") || strings.Contains(view, "batch-one.mp3") || strings.Contains(view, first.Title) {
			t.Errorf("completed first-batch row returned in a later rendered state:\n%s", view)
		}
	}
	wantPhases := []string{"Acquire and prepare media", "Transfer media", "Update playlists", "Reconcile managed files"}
	if len(snapshot.CompletedPhases) != len(wantPhases) {
		t.Fatalf("overall completed phases = %+v, want %v", snapshot.CompletedPhases, wantPhases)
	}
	for index, want := range wantPhases {
		if got := snapshot.CompletedPhases[index].Name; got != want {
			t.Errorf("completed phase %d = %q, want %q", index, got, want)
		}
	}
	if summary := renderFinalUpdateSummary(snapshot, false); !strings.Contains(summary, "network downloads 2 operations") || !strings.Contains(summary, "2/2 files, "+formatBytes(300)) || !strings.Contains(summary, "2 episodes | 2 operations") {
		t.Fatalf("final summary lost cumulative batch results:\n%s", summary)
	}
}

func TestNextBatchTransitionPreservesActiveAndFailedCopyRows(t *testing.T) {
	for _, test := range []struct {
		name       string
		copyErr    error
		wantStatus string
	}{
		{name: "active copy", wantStatus: "Transferring media"},
		{name: "failed copy", copyErr: errors.New("synthetic copy failure"), wantStatus: "failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := newUpdateProgress(time.Now(), "")
			state.snapshot.DeviceReady = true
			state.snapshot.DeviceConfigReady = true
			state.snapshot.PlaybackReady = true
			state.HandleFile(applicationdevice.FileProgress{Phase: "copy", Batch: 1, Total: 1})
			state.HandleFile(applicationdevice.FileProgress{Phase: "copy", Batch: 1, Started: true, Total: 1, Relative: "Podcasts/news/preserved.mp3", TotalBytes: 100})
			if test.copyErr != nil {
				state.HandleFile(applicationdevice.FileProgress{Phase: "copy", Batch: 1, Total: 1, Relative: "Podcasts/news/preserved.mp3", Err: test.copyErr})
			}
			state.HandlePreparation(applicationdevice.PreparationEvent{
				Stage:   applicationdevice.PreparationAcquisitionQueued,
				Episode: catalog.Episode{FeedID: 1, GUID: "next", Title: "Next episode"},
			}, nil)

			view := renderUpdateProgress(state.Snapshot(), 120, 30, ">", progress.New(), false, false)
			if !strings.Contains(view, "preserved.mp3") || !strings.Contains(view, test.wantStatus) {
				t.Fatalf("next-batch event hid %s copy details:\n%s", test.name, view)
			}
		})
	}
}
