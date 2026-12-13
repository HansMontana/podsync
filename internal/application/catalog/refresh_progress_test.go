package catalog_test

import (
	"context"
	"testing"
	"time"

	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestRefreshFeedsReportsStartAndCompletionBeforeSlowFeedFinishes(t *testing.T) {
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	reader := progressFeedReader{slowFeedID: 2, slowStarted: slowStarted, releaseSlow: releaseSlow}
	repository := &recordingRepository{state: catalog.Catalog{Feeds: []catalog.Feed{
		{ID: 1, Name: "one", URL: "https://example.com/one.xml"},
		{ID: 2, Name: "two", URL: "https://example.com/two.xml"},
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	completedEvents := make(chan applicationcatalog.RefreshProgress, 2)
	startedEvents := make(chan applicationcatalog.RefreshProgress, 2)
	result := make(chan error, 1)
	go func() {
		_, err := applicationcatalog.RefreshFeedsWithProgress(
			ctx, repository, reader,
			[]applicationcatalog.RefreshRequest{{FeedID: 1}, {FeedID: 2}},
			func(event applicationcatalog.RefreshProgress) {
				switch event.Stage {
				case applicationcatalog.RefreshFeedStarted:
					startedEvents <- event
				case applicationcatalog.RefreshFeedCompleted:
					completedEvents <- event
				}
			},
		)
		result <- err
	}()

	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("slow feed did not start")
	}
	startedSlowFeed := false
	for range 2 {
		select {
		case event := <-startedEvents:
			if event.FeedID == 2 && event.FeedName == "two" && event.Total == 2 {
				startedSlowFeed = true
			}
		case <-time.After(5 * time.Second):
			t.Fatal("feed start events were not reported")
		}
	}
	if !startedSlowFeed {
		t.Fatal("slow feed start was not reported")
	}
	select {
	case event := <-completedEvents:
		if event.FeedID != 1 || event.Completed != 1 || event.Total != 2 || event.Err != nil {
			t.Fatalf("first refresh progress = %+v, want completed fast feed 1 of 2", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fast feed completion was not reported while the slow feed was blocked")
	}

	close(releaseSlow)
	select {
	case event := <-completedEvents:
		if event.FeedID != 2 || event.Completed != 2 || event.Total != 2 || event.Err != nil {
			t.Fatalf("second refresh progress = %+v, want completed feed 2 of 2", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slow feed completion was not reported")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("RefreshFeedsWithProgress() returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RefreshFeedsWithProgress() did not return")
	}
}
