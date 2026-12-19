package catalog_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/rss"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestRefreshFeedsIsolatesEmptyFeedApplicationFailure(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/empty" {
			_, _ = fmt.Fprint(w, `<rss><channel><title>Empty</title></channel></rss>`)
			return
		}
		_, _ = fmt.Fprint(w, `<rss><channel><title>Updated</title><item><guid>new</guid><title>Episode</title><enclosure url="https://example.com/new.mp3" type="audio/mpeg"/></item></channel></rss>`)
	}))
	defer server.Close()

	repository, err := sqlitecatalog.NewSQLiteRepository(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	want := catalog.Catalog{
		Feeds:    []catalog.Feed{{ID: 1, URL: server.URL + "/empty"}, {ID: 2, URL: server.URL + "/ok"}},
		Episodes: []catalog.Episode{{FeedID: 1, GUID: "retained"}},
	}
	if err := repository.Save(want); err != nil {
		t.Fatal(err)
	}

	report, err := applicationcatalog.RefreshFeeds(
		context.Background(), repository, rss.NewReader(server.Client()),
		[]applicationcatalog.RefreshRequest{{FeedID: 1}, {FeedID: 2}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if report.Refreshed != 1 || len(report.Failures) != 1 || report.Failures[0].FeedID != 1 {
		t.Fatalf("refresh report = %+v, want successful feed 2 and isolated failure for feed 1", report)
	}
	got, err := repository.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Episodes) != 2 || got.Episodes[0].GUID != "retained" || got.Episodes[1].GUID != "new" {
		t.Fatalf("catalog = %+v, want retained feed 1 episode and refreshed feed 2 episode", got.Episodes)
	}
}

func TestRefreshFeedsRejectedCandidateDoesNotContaminateNextResult(t *testing.T) {
	initial := catalog.Catalog{
		Feeds: []catalog.Feed{
			{ID: 1, Name: "First", URL: "https://example.com/first.xml"},
			{ID: 2, Name: "Second", URL: "https://example.com/second.xml"},
		},
		Episodes: []catalog.Episode{
			{FeedID: 1, GUID: "first-old"},
			{FeedID: 2, GUID: "second-old"},
		},
	}
	repository := &recordingRepository{state: initial}
	reader := rejectedCandidateReader{}
	var events []applicationcatalog.RefreshProgress

	report, err := applicationcatalog.RefreshFeedsWithProgress(
		context.Background(), repository, reader,
		[]applicationcatalog.RefreshRequest{{FeedID: 1}, {FeedID: 2}},
		func(event applicationcatalog.RefreshProgress) { events = append(events, event) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if report.Refreshed != 1 || len(report.Failures) != 1 || report.Failures[0].FeedID != 1 {
		t.Fatalf("refresh report = %+v, want successful feed 2 and isolated failure for feed 1", report)
	}
	var fetchCompletions, applyFailures int
	for _, event := range events {
		switch event.Stage {
		case applicationcatalog.RefreshFeedCompleted:
			fetchCompletions++
			if event.FeedID == 1 && event.Err != nil {
				t.Fatalf("rejected application was incorrectly reported as fetch failure: %+v", event)
			}
		case applicationcatalog.RefreshFeedApplyFailed:
			applyFailures++
			if event.FeedID != 1 || event.Err == nil {
				t.Fatalf("apply failure event = %+v, want feed 1 and error", event)
			}
		}
	}
	if fetchCompletions != 2 || applyFailures != 1 {
		t.Fatalf("fetch completions/apply failures = %d/%d, want 2/1: %+v", fetchCompletions, applyFailures, events)
	}
	if repository.saves != 1 {
		t.Fatalf("catalog saves = %d, want one save for successful result", repository.saves)
	}
	want := catalog.Catalog{
		Feeds: []catalog.Feed{
			initial.Feeds[0],
			{ID: 2, Name: "Second updated", URL: initial.Feeds[1].URL},
		},
		Episodes: []catalog.Episode{
			{FeedID: 1, GUID: "first-old"},
			{FeedID: 2, GUID: "second-new"},
		},
	}
	if !reflect.DeepEqual(repository.state, want) {
		t.Fatalf("catalog after batch refresh = %+v, want %+v", repository.state, want)
	}
}

type rejectedCandidateReader struct{}

func (rejectedCandidateReader) Fetch(context.Context, catalog.Feed) (applicationcatalog.FetchResult, error) {
	return applicationcatalog.FetchResult{Body: []byte("refresh")}, nil
}

func (rejectedCandidateReader) Parse(_ applicationcatalog.FetchResult, feed catalog.Feed) (catalog.Feed, []catalog.Episode, error) {
	if feed.ID == 1 {
		feed.Name = "Rejected candidate"
		feed.URL = "not-a-feed-url"
		return feed, []catalog.Episode{{FeedID: 1, GUID: "first-new"}}, nil
	}
	feed.Name = "Second updated"
	return feed, []catalog.Episode{{FeedID: 2, GUID: "second-new"}}, nil
}
