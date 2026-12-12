package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/media"
)

func TestProcessingQueueCancellationReportsCancelledOperation(t *testing.T) {
	resolver := media.Resolver{1: "podcast"}
	items := acquisitionTestItems(2, resolver, func(index int) string {
		return fmt.Sprintf("https://server-%d.example/episode.ogg", index)
	})
	operations := newGatedProcessingMediaOperations(items)
	var queued, started, completed, cancelled atomic.Int32
	queuedEvents := make(chan struct{}, len(items))
	options := EpisodeSyncOptions{MediaOps: operations, ReportPreparation: func(event PreparationEvent) {
		switch event.Stage {
		case PreparationProcessingQueued:
			queued.Add(1)
			queuedEvents <- struct{}{}
		case PreparationProcessingStarted:
			started.Add(1)
		case PreparationProcessingCompleted:
			completed.Add(1)
		case PreparationProcessingCancelled:
			cancelled.Add(1)
		}
	}}
	ctx, cancel := context.WithCancel(context.Background())
	staging := t.TempDir()
	finished := make(chan acquisitionBatchResult, 1)
	go func() {
		finished <- acquireEpisodeBatch(ctx, &http.Client{}, staging, items, nil, resolver, options)
	}()
	for range items {
		select {
		case episode := <-operations.downloadStarted:
			close(operations.downloadRelease[episode.GUID])
		case <-time.After(5 * time.Second):
			cancel()
			operations.releaseAll()
			t.Fatal("both downloads did not start")
		}
	}
	for range items {
		select {
		case <-queuedEvents:
		case <-time.After(5 * time.Second):
			cancel()
			operations.releaseAll()
			t.Fatal("both processing operations were not queued")
		}
	}
	select {
	case <-operations.processingStarted:
	case <-time.After(5 * time.Second):
		cancel()
		operations.releaseAll()
		t.Fatal("first processing operation did not start")
	}
	cancel()
	select {
	case batch := <-finished:
		if !errors.Is(batch.fatal, context.Canceled) {
			t.Fatalf("acquisition batch fatal = %v, want context.Canceled", batch.fatal)
		}
	case <-time.After(5 * time.Second):
		operations.releaseAll()
		t.Fatal("processing workers did not stop after cancellation")
	}
	if queued.Load() != 2 || started.Load() != 1 || cancelled.Load() != 1 || completed.Load() != 1 {
		t.Fatalf("processing events queued/started/completed/cancelled = %d/%d/%d/%d, want 2/1/1/1", queued.Load(), started.Load(), completed.Load(), cancelled.Load())
	}
}
