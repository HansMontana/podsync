package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestAcquisitionBatchRunsAtMostFourDownloadsConcurrently(t *testing.T) {
	const total = 6
	release := make(chan struct{})
	operations := &gatedMediaOperations{started: make(chan catalog.Episode, total), release: release}
	resolver := media.Resolver{1: "podcast"}
	var callbackActive atomic.Bool
	var concurrentCallbacks atomic.Bool
	var activeEvents, maximumActiveEvents atomic.Int32
	var completedWorkers atomic.Int32
	options := EpisodeSyncOptions{MediaOps: operations, ReportPreparation: func(event PreparationEvent) {
		if !callbackActive.CompareAndSwap(false, true) {
			concurrentCallbacks.Store(true)
		}
		runtime.Gosched()
		switch event.Stage {
		case PreparationAcquisitionStarted:
			active := activeEvents.Add(1)
			for maximum := maximumActiveEvents.Load(); active > maximum; maximum = maximumActiveEvents.Load() {
				if maximumActiveEvents.CompareAndSwap(maximum, active) {
					break
				}
			}
		case PreparationAcquired:
			activeEvents.Add(-1)
		case PreparationAcquisitionWorkerCompleted:
			completedWorkers.Add(1)
		}
		callbackActive.Store(false)
	}}
	items := acquisitionTestItems(total, resolver, func(index int) string {
		return fmt.Sprintf("https://server-%d.example/episode.ogg", index)
	})
	staging := t.TempDir()
	finished := make(chan acquisitionBatchResult, 1)
	go func() {
		finished <- acquireEpisodeBatch(context.Background(), &http.Client{}, staging, items, nil, resolver, options)
	}()
	for index := 0; index < episodeDownloadWorkers; index++ {
		select {
		case <-operations.started:
		case <-time.After(5 * time.Second):
			t.Fatal("four independent episode acquisitions did not start")
		}
	}
	if got := operations.active.Load(); got != episodeDownloadWorkers {
		t.Fatalf("active acquisitions = %d, want %d", got, episodeDownloadWorkers)
	}
	close(release)
	batch := <-finished
	if batch.fatal != nil || len(batch.outcomes) != total {
		t.Fatalf("acquisition batch fatal=%v outcomes=%d, want all %d outcomes", batch.fatal, len(batch.outcomes), total)
	}
	if got := operations.maximum.Load(); got != episodeDownloadWorkers {
		t.Fatalf("maximum concurrent acquisitions = %d, want %d", got, episodeDownloadWorkers)
	}
	if got := maximumActiveEvents.Load(); got != episodeDownloadWorkers || activeEvents.Load() != 0 {
		t.Fatalf("progress active maximum/final = %d/%d, want %d/0", got, activeEvents.Load(), episodeDownloadWorkers)
	}
	if concurrentCallbacks.Load() {
		t.Fatal("preparation callbacks ran concurrently")
	}
	if got := completedWorkers.Load(); got != total {
		t.Fatalf("completed acquisition workers = %d, want %d", got, total)
	}
	if got := operations.active.Load(); got != 0 {
		t.Fatalf("active acquisitions after completion = %d, want 0", got)
	}
	removeAcquisitionTestFiles(batch)
}

func TestAcquisitionBatchIsolatesEpisodeLocalFailures(t *testing.T) {
	release := make(chan struct{})
	close(release)
	operations := &gatedMediaOperations{
		started: make(chan catalog.Episode, 3), release: release,
		failures: map[string]error{"episode-1": errors.New("connection reset")},
	}
	resolver := media.Resolver{1: "podcast"}
	items := acquisitionTestItems(3, resolver, func(index int) string {
		return fmt.Sprintf("https://server-%d.example/episode.ogg", index)
	})
	batch := acquireEpisodeBatch(context.Background(), &http.Client{}, t.TempDir(), items, nil, resolver, EpisodeSyncOptions{MediaOps: operations})
	if batch.fatal != nil || len(batch.outcomes) != len(items) {
		t.Fatalf("episode-local failure interrupted batch: fatal=%v outcomes=%d", batch.fatal, len(batch.outcomes))
	}
	failed := 0
	for _, outcome := range batch.outcomes {
		if outcome.err != nil {
			failed++
		}
	}
	if failed != 1 {
		t.Fatalf("failed outcomes = %d, want one", failed)
	}
	removeAcquisitionTestFiles(batch)
}

func TestAcquisitionBatchDownloadsIdenticalMediaOnceAndKeepsEpisodeCopiesIndependent(t *testing.T) {
	release := make(chan struct{})
	close(release)
	operations := &gatedMediaOperations{started: make(chan catalog.Episode, 2), release: release}
	resolver := media.Resolver{1: "podcast"}
	items := acquisitionTestItems(2, resolver, func(int) string { return "https://shared.example/episode.ogg" })
	batch := acquireEpisodeBatch(context.Background(), &http.Client{}, t.TempDir(), items, nil, resolver, EpisodeSyncOptions{MediaOps: operations})
	if batch.fatal != nil || len(batch.outcomes) != 2 {
		t.Fatalf("shared acquisition result fatal=%v outcomes=%d", batch.fatal, len(batch.outcomes))
	}
	if got := len(operations.started); got != 1 {
		t.Fatalf("identical media acquisitions = %d, want one", got)
	}
	first, second := batch.outcomes[items[0]], batch.outcomes[items[1]]
	if first.err != nil || second.err != nil || first.target == second.target {
		t.Fatalf("episode outcomes = %+v / %+v; want separate successful targets", first, second)
	}
	if len(first.paths) != 1 || len(second.paths) != 1 || first.paths[0] == second.paths[0] {
		t.Fatalf("staged episode copies = %v / %v, want independent files", first.paths, second.paths)
	}
	removeAcquisitionTestFiles(batch)
}

func TestSharedAcquisitionStagesOnlyOneCopyPerEpisode(t *testing.T) {
	resolver := media.Resolver{1: "podcast"}
	items := acquisitionTestItems(2, resolver, func(int) string { return "https://shared.example/episode.mp3" })
	for _, item := range items {
		item.episode.Enclosure.Type = "audio/mpeg"
		item.episode.Enclosure.Length = 3 << 30 / 2
	}
	chunks := episodePreparationChunks(items, 3<<30)
	if len(chunks) != 1 || len(chunks[0]) != 2 {
		t.Fatalf("shared episode chunk sizes = %v, want both episodes together", chunkSizes(chunks))
	}

	operations := &stagingSizeMediaOperations{mediaBytes: 64 * 1024}
	staging := t.TempDir()
	batch := acquireEpisodeBatch(context.Background(), &http.Client{}, staging, chunks[0], nil, resolver, EpisodeSyncOptions{MediaOps: operations})
	if batch.fatal != nil || len(batch.outcomes) != len(items) {
		t.Fatalf("shared acquisition result fatal=%v outcomes=%d", batch.fatal, len(batch.outcomes))
	}
	if operations.acquisitions != 1 {
		t.Fatalf("identical media acquisitions = %d, want one", operations.acquisitions)
	}
	if operations.peakFiles != len(items) || operations.peakBytes != int64(len(items))*operations.mediaBytes {
		t.Fatalf("peak staged copies = %d files/%d bytes, want %d files/%d bytes", operations.peakFiles, operations.peakBytes, len(items), int64(len(items))*operations.mediaBytes)
	}
	removeAcquisitionTestFiles(batch)
}

func TestMediaProcessingStartsWhileOtherDownloadsRemainActive(t *testing.T) {
	resolver := media.Resolver{1: "podcast"}
	items := acquisitionTestItems(5, resolver, func(index int) string {
		return fmt.Sprintf("https://server-%d.example/episode.ogg", index)
	})
	operations := newGatedProcessingMediaOperations(items)
	staging := t.TempDir()
	var activeProcessingEvents, maxProcessingEvents atomic.Int32
	var queuedProcessingEvents atomic.Int32
	var wrongProcessingOperation atomic.Bool
	options := EpisodeSyncOptions{MediaOps: operations, ReportPreparation: func(event PreparationEvent) {
		switch event.Stage {
		case PreparationProcessingQueued:
			if event.Operation != ProcessingExtractAudio {
				wrongProcessingOperation.Store(true)
			}
			queuedProcessingEvents.Add(1)
		case PreparationProcessingStarted:
			if event.Operation != ProcessingExtractAudio {
				wrongProcessingOperation.Store(true)
			}
			active := activeProcessingEvents.Add(1)
			for maximum := maxProcessingEvents.Load(); active > maximum; maximum = maxProcessingEvents.Load() {
				if maxProcessingEvents.CompareAndSwap(maximum, active) {
					break
				}
			}
		case PreparationProcessingCompleted:
			if event.Operation != ProcessingExtractAudio {
				wrongProcessingOperation.Store(true)
			}
			activeProcessingEvents.Add(-1)
		}
	}}
	finished := make(chan acquisitionBatchResult, 1)
	go func() {
		finished <- acquireEpisodeBatch(context.Background(), &http.Client{}, staging, items, nil, resolver, options)
	}()
	for index := 0; index < episodeDownloadWorkers; index++ {
		select {
		case <-operations.downloadStarted:
		case <-time.After(5 * time.Second):
			operations.releaseAll()
			t.Fatal("four network acquisitions did not start")
		}
	}
	close(operations.downloadRelease[items[0].episode.GUID])
	select {
	case <-operations.processingStarted:
	case <-time.After(5 * time.Second):
		operations.releaseAll()
		t.Fatal("media processing did not start after the first acquisition")
	}
	if got := operations.activeDownloads.Load(); got != episodeDownloadWorkers-1 {
		operations.releaseAll()
		t.Fatalf("downloads still active when processing began = %d, want %d", got, episodeDownloadWorkers-1)
	}
	operations.releaseAll()
	close(operations.processRelease)
	batch := <-finished
	if batch.fatal != nil || len(batch.outcomes) != len(items) {
		t.Fatalf("processing pipeline fatal=%v outcomes=%d", batch.fatal, len(batch.outcomes))
	}
	if got := operations.maximumProcessing.Load(); got != 1 {
		t.Fatalf("maximum simultaneous media processing operations = %d, want 1", got)
	}
	if maxProcessingEvents.Load() != 1 || activeProcessingEvents.Load() != 0 || queuedProcessingEvents.Load() != int32(len(items)) {
		t.Fatalf("processing progress active max/final/queued = %d/%d/%d, want 1/0/%d", maxProcessingEvents.Load(), activeProcessingEvents.Load(), queuedProcessingEvents.Load(), len(items))
	}
	if wrongProcessingOperation.Load() {
		t.Fatal("video preparation progress did not identify audio extraction")
	}
	removeAcquisitionTestFiles(batch)
}

func TestEpisodeResultAggregationKeepsInputOrderAfterOutOfOrderAcquisition(t *testing.T) {
	resolver := media.Resolver{1: "podcast"}
	episodes := []catalog.Episode{
		{FeedID: 1, GUID: "first", Title: "First", Enclosure: catalog.Enclosure{URL: "https://first.example/audio.ogg", Type: "audio/ogg"}},
		{FeedID: 1, GUID: "second", Title: "Second", Enclosure: catalog.Enclosure{URL: "https://second.example/audio.ogg", Type: "audio/ogg"}},
		{FeedID: 1, GUID: "third", Title: "Third", Enclosure: catalog.Enclosure{URL: "https://third.example/audio.ogg", Type: "audio/ogg"}},
	}
	operations := &orderedAcquisitionOperations{
		started: make(chan string, len(episodes)),
		release: map[string]chan struct{}{
			"first": make(chan struct{}), "second": make(chan struct{}), "third": make(chan struct{}),
		},
	}
	files := &recordingDeviceFiles{DeviceFiles: realDeviceFiles()}
	staging, deviceRoot := t.TempDir(), t.TempDir()
	acquired := make(chan string, len(episodes))
	ready := make(chan string, len(episodes))
	finished := make(chan error, 1)
	go func() {
		_, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(
			context.Background(), &http.Client{}, staging, deviceRoot, episodes, nil, nil, nil, resolver,
			EpisodeSyncOptions{MediaOps: operations, Files: files, ReportPreparation: func(event PreparationEvent) {
				if event.Stage == PreparationAcquired {
					acquired <- event.Episode.GUID
				}
				if event.Stage == PreparationEpisodeReady {
					ready <- event.Episode.GUID
				}
			}}, nil, nil, nil,
		)
		finished <- err
	}()
	for range episodes {
		select {
		case <-operations.started:
		case <-time.After(5 * time.Second):
			t.Fatal("all independent acquisitions did not start")
		}
	}
	var completionOrder []string
	for _, guid := range []string{"third", "second", "first"} {
		close(operations.release[guid])
		select {
		case completed := <-acquired:
			completionOrder = append(completionOrder, completed)
			if completed != guid {
				t.Fatalf("acquisition completed as %q, wanted %q", completed, guid)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("acquisition %q did not complete", guid)
		}
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if len(files.plans) == 0 {
		t.Fatal("no chunk file plan was applied")
	}
	wantPaths := make([]string, len(episodes))
	wantReady := make([]string, len(episodes))
	for index, episode := range episodes {
		wantPaths[index] = resolver.RelativePathFor(episode)
		wantReady[index] = episode.GUID
	}
	gotPaths := make([]string, len(files.plans[0].Copies))
	for index, copy := range files.plans[0].Copies {
		gotPaths[index] = copy.Relative
	}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("device copy order = %v, want input order %v", gotPaths, wantPaths)
	}
	var readyOrder []string
	for range episodes {
		readyOrder = append(readyOrder, <-ready)
	}
	if !slices.Equal(readyOrder, wantReady) {
		t.Fatalf("prepared result order = %v, want input order %v", readyOrder, wantReady)
	}
}

func TestAcquisitionBatchCancelsOutstandingWorkersOnHostFailure(t *testing.T) {
	operations := &gatedMediaOperations{
		started: make(chan catalog.Episode, 5), release: make(chan struct{}),
		failures: map[string]error{"episode-0": syscall.ENOSPC},
	}
	resolver := media.Resolver{1: "podcast"}
	items := acquisitionTestItems(5, resolver, func(index int) string {
		return fmt.Sprintf("https://server-%d.example/episode.ogg", index)
	})
	staging := t.TempDir()
	batch := acquireEpisodeBatch(context.Background(), &http.Client{}, staging, items, nil, resolver, EpisodeSyncOptions{MediaOps: operations})
	if !errors.Is(batch.fatal, syscall.ENOSPC) {
		t.Fatalf("fatal acquisition error = %v, want ENOSPC", batch.fatal)
	}
	if got := operations.active.Load(); got != 0 {
		t.Fatalf("active workers after fatal failure = %d, want 0", got)
	}
	if len(batch.outcomes) > episodeDownloadWorkers {
		t.Fatalf("started %d jobs after fatal cancellation, limit is %d", len(batch.outcomes), episodeDownloadWorkers)
	}
	removeAcquisitionTestFiles(batch)
}

func TestAcquisitionBatchHonorsCallerCancellation(t *testing.T) {
	operations := &gatedMediaOperations{started: make(chan catalog.Episode, 5), release: make(chan struct{})}
	resolver := media.Resolver{1: "podcast"}
	items := acquisitionTestItems(5, resolver, func(index int) string {
		return fmt.Sprintf("https://server-%d.example/episode.ogg", index)
	})
	staging := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan acquisitionBatchResult, 1)
	go func() {
		finished <- acquireEpisodeBatch(ctx, &http.Client{}, staging, items, nil, resolver, EpisodeSyncOptions{MediaOps: operations})
	}()
	for index := 0; index < episodeDownloadWorkers; index++ {
		select {
		case <-operations.started:
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("four acquisitions did not start before cancellation")
		}
	}
	cancel()
	batch := <-finished
	if !errors.Is(batch.fatal, context.Canceled) {
		t.Fatalf("cancellation error = %v, want context.Canceled", batch.fatal)
	}
	if got := operations.active.Load(); got != 0 {
		t.Fatalf("active workers after cancellation = %d, want 0", got)
	}
	removeAcquisitionTestFiles(batch)
}

func BenchmarkEpisodeAcquisitionLatency(b *testing.B) {
	const total = 8
	resolver := media.Resolver{1: "podcast"}
	items := acquisitionTestItems(total, resolver, func(index int) string {
		return fmt.Sprintf("https://server-%d.example/episode.ogg", index)
	})
	for _, variant := range []struct {
		name    string
		workers int
	}{
		{name: "sequential", workers: 1},
		{name: "two-workers", workers: 2},
		{name: "four-workers", workers: 4},
		{name: "eight-workers", workers: 8},
	} {
		b.Run(variant.name, func(b *testing.B) {
			staging := b.TempDir()
			operations := &latencyMediaOperations{delay: 10 * time.Millisecond}
			options := EpisodeSyncOptions{MediaOps: operations}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				batch := acquireEpisodeBatchWithWorkers(context.Background(), &http.Client{}, staging, items, nil, resolver, options, variant.workers)
				if batch.fatal != nil || len(batch.outcomes) != total {
					b.Fatalf("batch fatal=%v outcomes=%d", batch.fatal, len(batch.outcomes))
				}
				removeAcquisitionTestFiles(batch)
			}
		})
	}
}

type stagingSizeMediaOperations struct {
	mediaBytes   int64
	acquisitions int
	peakFiles    int
	peakBytes    int64
}

func (*stagingSizeMediaOperations) MaxDownloadSize() int64 { return chunkTargetBytes }

func (*stagingSizeMediaOperations) ReleaseCacheCandidate(catalog.Episode, deviceport.CachedMediaCandidate) {
}

func (*stagingSizeMediaOperations) ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	return deviceport.CachedMediaCandidate{}, false, nil
}

func (operations *stagingSizeMediaOperations) AcquireEpisode(_ context.Context, _ *http.Client, _ catalog.Episode, staging string, _ *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	operations.acquisitions++
	file, err := os.CreateTemp(staging, "shared-acquisition-test-*")
	if err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	if err := file.Truncate(operations.mediaBytes); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	return deviceport.DownloadedMedia{Path: file.Name(), Source: deviceport.MediaSourceNetwork}, false, nil
}

func (*stagingSizeMediaOperations) PrepareEpisode(_ context.Context, _ catalog.Episode, _ string, acquired deviceport.DownloadedMedia, _ deviceport.MediaProcessingReporter) (deviceport.DownloadedMedia, bool, error) {
	return acquired, false, nil
}

func (*stagingSizeMediaOperations) NeedsNormalization(string, catalog.Episode) (bool, error) {
	return false, nil
}

func (operations *stagingSizeMediaOperations) NormalizeMP3(_ context.Context, path, _ string, _ catalog.Episode) (bool, error) {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	var files int
	var bytes int64
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return false, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		files++
		bytes += info.Size()
	}
	if files > operations.peakFiles {
		operations.peakFiles = files
	}
	if bytes > operations.peakBytes {
		operations.peakBytes = bytes
	}
	return false, nil
}
