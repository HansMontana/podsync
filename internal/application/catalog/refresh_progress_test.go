package catalog_test

import (
	"context"
	"errors"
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

func TestRefreshProgressConditionalAndIncompleteSequences(t *testing.T) {
	state := catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, Name: "one", URL: "https://example.com/one.xml"}}}
	for _, test := range []struct {
		name       string
		requests   []applicationcatalog.RefreshRequest
		reader     applicationcatalog.FeedReader
		loadError  error
		saveError  error
		wantStages []applicationcatalog.RefreshProgressStage
		wantFailed int
		wantOK     int
	}{
		{
			name:   "empty requests",
			reader: progressFeedReader{},
			wantStages: []applicationcatalog.RefreshProgressStage{
				applicationcatalog.RefreshStateLoadStarted, applicationcatalog.RefreshStateLoadCompleted,
			},
		},
		{
			name:     "not modified feed",
			requests: []applicationcatalog.RefreshRequest{{FeedID: 1}},
			reader:   notModifiedRefreshReader{}, wantOK: 1,
			wantStages: []applicationcatalog.RefreshProgressStage{
				applicationcatalog.RefreshStateLoadStarted, applicationcatalog.RefreshStateLoadCompleted,
				applicationcatalog.RefreshFetchStarted, applicationcatalog.RefreshFeedStarted,
				applicationcatalog.RefreshFeedCompleted, applicationcatalog.RefreshSaveSkipped,
			},
		},
		{
			name:     "all fetch failures",
			requests: []applicationcatalog.RefreshRequest{{FeedID: 1}},
			reader:   errorFetchReader{err: errors.New("fetch failed")}, wantFailed: 1,
			wantStages: []applicationcatalog.RefreshProgressStage{
				applicationcatalog.RefreshStateLoadStarted, applicationcatalog.RefreshStateLoadCompleted,
				applicationcatalog.RefreshFetchStarted, applicationcatalog.RefreshFeedStarted,
				applicationcatalog.RefreshFeedCompleted, applicationcatalog.RefreshSaveSkipped,
			},
		},
		{
			name: "state load failure has incomplete events", requests: []applicationcatalog.RefreshRequest{{FeedID: 1}},
			reader: progressFeedReader{}, loadError: errors.New("load failed"),
			wantStages: []applicationcatalog.RefreshProgressStage{applicationcatalog.RefreshStateLoadStarted},
		},
		{
			name: "save failure has incomplete events", requests: []applicationcatalog.RefreshRequest{{FeedID: 1}},
			reader:    fixedRefreshReader{parsedFeed: &catalog.Feed{ID: 1, Name: "changed", URL: state.Feeds[0].URL}},
			saveError: errors.New("save failed"),
			wantStages: []applicationcatalog.RefreshProgressStage{
				applicationcatalog.RefreshStateLoadStarted, applicationcatalog.RefreshStateLoadCompleted,
				applicationcatalog.RefreshFetchStarted, applicationcatalog.RefreshFeedStarted,
				applicationcatalog.RefreshFeedCompleted, applicationcatalog.RefreshApplyStarted,
				applicationcatalog.RefreshApplyCompleted, applicationcatalog.RefreshSaveStarted,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := &progressTestRepository{state: state, loadError: test.loadError, saveError: test.saveError}
			var events []applicationcatalog.RefreshProgress
			report, err := applicationcatalog.RefreshFeedsWithProgress(context.Background(), repository, test.reader, test.requests, func(event applicationcatalog.RefreshProgress) { events = append(events, event) })
			wantError := test.loadError != nil || test.saveError != nil
			if wantError != (err != nil) {
				t.Fatalf("error = %v, want fatal error", err)
			}
			stages := make([]applicationcatalog.RefreshProgressStage, len(events))
			for i, event := range events {
				stages[i] = event.Stage
			}
			if len(stages) != len(test.wantStages) {
				t.Fatalf("stages = %v, want %v", stages, test.wantStages)
			}
			for i := range stages {
				if stages[i] != test.wantStages[i] {
					t.Fatalf("stages = %v, want %v", stages, test.wantStages)
				}
			}
			if len(report.Failures) != test.wantFailed {
				t.Fatalf("report failures = %d, want %d", len(report.Failures), test.wantFailed)
			}
			if report.Refreshed != test.wantOK {
				t.Fatalf("report refreshed = %d, want %d", report.Refreshed, test.wantOK)
			}
		})
	}
}

type errorFetchReader struct{ err error }

func (reader errorFetchReader) Fetch(context.Context, catalog.Feed) (applicationcatalog.FetchResult, error) {
	return applicationcatalog.FetchResult{}, reader.err
}

func (reader errorFetchReader) Parse(applicationcatalog.FetchResult, catalog.Feed) (catalog.Feed, []catalog.Episode, error) {
	panic("Parse called after fetch failure")
}

type notModifiedRefreshReader struct{}

func (notModifiedRefreshReader) Fetch(context.Context, catalog.Feed) (applicationcatalog.FetchResult, error) {
	return applicationcatalog.FetchResult{NotModified: true}, nil
}
func (notModifiedRefreshReader) Parse(applicationcatalog.FetchResult, catalog.Feed) (catalog.Feed, []catalog.Episode, error) {
	panic("Parse called for not-modified response")
}

type progressTestRepository struct {
	state     catalog.Catalog
	loadError error
	saveError error
}

func (repository *progressTestRepository) Load() (catalog.Catalog, error) {
	return repository.state, repository.loadError
}
func (repository *progressTestRepository) Save(state catalog.Catalog) error {
	if repository.saveError != nil {
		return repository.saveError
	}
	repository.state = state
	return nil
}
func (repository *progressTestRepository) Close() error { return nil }
