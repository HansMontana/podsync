package catalog_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/rss"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestRefreshFeedReplacesOnlyTargetFeedAndPersistsMetadata(t *testing.T) {
	rssBody := `<rss><channel><title>Updated feed</title><item><guid>new-episode</guid><title>New episode</title><enclosure url="https://example.com/new.mp3" type="audio/mpeg" length="42"/></item></channel></rss>`
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"updated"`)
		w.Header().Set("Last-Modified", "Wed, 02 Sep 2026 14:39:34 +0200")
		_, _ = w.Write([]byte(rssBody))
	}))
	defer server.Close()

	repository, err := sqlitecatalog.NewSQLiteRepository(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("NewSQLiteRepository() returned error: %v", err)
	}
	defer repository.Close()

	wantOther := catalog.Episode{
		FeedID:    2,
		GUID:      "other-episode",
		Enclosure: catalog.Enclosure{URL: "https://example.com/other.mp3", Type: "audio/mpeg"},
	}
	initial := catalog.Catalog{
		Feeds: []catalog.Feed{
			{ID: 1, Name: "Old feed", URL: server.URL},
			{ID: 2, Name: "Other feed", URL: "https://example.org/feed.xml"},
		},
		Episodes: []catalog.Episode{
			{FeedID: 1, GUID: "old-episode", Enclosure: catalog.Enclosure{URL: "https://example.com/old.mp3"}},
			wantOther,
		},
	}
	if err := repository.Save(initial); err != nil {
		t.Fatalf("initial Save() returned error: %v", err)
	}

	if err := applicationcatalog.RefreshFeed(context.Background(), repository, rss.NewReader(server.Client()), 1); err != nil {
		t.Fatalf("RefreshFeed() returned error: %v", err)
	}

	got, err := repository.Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if got.Feeds[0].Name != "Updated feed" || got.Feeds[0].ETag != `"updated"` {
		t.Fatalf("got refreshed feed %+v", got.Feeds[0])
	}
	if len(got.Episodes) != 2 || got.Episodes[0].GUID != "new-episode" || got.Episodes[1].GUID != "other-episode" {
		t.Fatalf("got episodes %+v", got.Episodes)
	}
	if got.Episodes[0].Enclosure.Length != 42 {
		t.Fatalf("got refreshed enclosure %+v", got.Episodes[0].Enclosure)
	}
}

func TestRefreshFeedWithArchiveRetainsEpisodesOutsideRSSWindow(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<rss><channel><title>Archive</title><item><guid>new</guid><title>New</title><enclosure url="https://example.com/new.mp3" type="audio/mpeg"/></item></channel></rss>`))
	}))
	defer server.Close()
	repository, err := sqlitecatalog.NewSQLiteRepository(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	initial := catalog.Catalog{
		Feeds: []catalog.Feed{
			{ID: 1, URL: server.URL},
			{ID: 2, URL: "https://example.org/other.xml"},
		},
		Episodes: []catalog.Episode{
			{FeedID: 1, GUID: "old", Enclosure: catalog.Enclosure{URL: "https://example.com/old.mp3"}},
			{FeedID: 2, GUID: "other", Enclosure: catalog.Enclosure{URL: "https://example.org/other.mp3"}},
		},
	}
	if err := repository.Save(initial); err != nil {
		t.Fatal(err)
	}
	if err := applicationcatalog.RefreshFeedWithArchive(context.Background(), repository, rss.NewReader(server.Client()), 1, true); err != nil {
		t.Fatal(err)
	}
	got, err := repository.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Episodes) != 3 {
		t.Fatalf("got episodes %+v", got.Episodes)
	}
	identities := make(map[string]struct{}, len(got.Episodes))
	for _, current := range got.Episodes {
		identities[current.IdentityKey()] = struct{}{}
	}
	for _, guid := range []string{"new", "old", "other"} {
		if _, exists := identities[(catalog.Episode{FeedID: map[string]int64{"new": 1, "old": 1, "other": 2}[guid], GUID: guid}).IdentityKey()]; !exists {
			t.Fatalf("missing retained episode %q: %+v", guid, got.Episodes)
		}
	}
}

func TestRefreshFeed304LeavesStateUnchanged(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != `"current"` {
			t.Errorf("missing conditional ETag header")
		}
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()

	repository, err := sqlitecatalog.NewSQLiteRepository(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("NewSQLiteRepository() returned error: %v", err)
	}
	defer repository.Close()

	want := catalog.Catalog{
		Feeds:    []catalog.Feed{{ID: 1, Name: "Current", URL: server.URL, ETag: `"current"`}},
		Episodes: []catalog.Episode{{FeedID: 1, GUID: "existing"}},
	}
	if err := repository.Save(want); err != nil {
		t.Fatalf("Save() returned error: %v", err)
	}

	if err := applicationcatalog.RefreshFeed(context.Background(), repository, rss.NewReader(server.Client()), 1); err != nil {
		t.Fatalf("RefreshFeed() returned error: %v", err)
	}
	got, err := repository.Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if len(got.Episodes) != 1 || got.Episodes[0].GUID != "existing" {
		t.Fatalf("got changed state %+v", got)
	}
}

func TestRefreshFeedMalformedRSSLeavesStateUnchanged(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<rss><channel><title>broken`))
	}))
	defer server.Close()

	repository, err := sqlitecatalog.NewSQLiteRepository(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("NewSQLiteRepository() returned error: %v", err)
	}
	defer repository.Close()

	want := catalog.Catalog{
		Feeds:    []catalog.Feed{{ID: 1, Name: "Current", URL: server.URL}},
		Episodes: []catalog.Episode{{FeedID: 1, GUID: "existing"}},
	}
	if err := repository.Save(want); err != nil {
		t.Fatalf("Save() returned error: %v", err)
	}

	if err := applicationcatalog.RefreshFeed(context.Background(), repository, rss.NewReader(server.Client()), 1); err == nil {
		t.Fatal("RefreshFeed() accepted malformed RSS")
	}
	got, err := repository.Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if len(got.Episodes) != 1 || got.Episodes[0].GUID != "existing" {
		t.Fatalf("got changed state %+v", got)
	}
}

func TestRefreshFeedsPersistsMultipleFeedsOnce(t *testing.T) {
	servers := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		guid := "one"
		if r.URL.Path == "/two" {
			guid = "two"
		}
		_, _ = fmt.Fprintf(w, `<rss><channel><title>%s</title><item><guid>%s</guid><title>Episode</title><enclosure url="https://example.com/%s.mp3" type="audio/mpeg"/></item></channel></rss>`, guid, guid, guid)
	}))
	defer servers.Close()

	repository, err := sqlitecatalog.NewSQLiteRepository(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.Save(catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: servers.URL + "/one"}, {ID: 2, URL: servers.URL + "/two"}}}); err != nil {
		t.Fatal(err)
	}
	var progress []applicationcatalog.RefreshProgress
	report, err := applicationcatalog.RefreshFeedsWithProgress(
		context.Background(), repository, rss.NewReader(servers.Client()),
		[]applicationcatalog.RefreshRequest{{FeedID: 1}, {FeedID: 2}},
		func(event applicationcatalog.RefreshProgress) { progress = append(progress, event) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if report.Refreshed != 2 || len(report.Failures) != 0 {
		t.Fatalf("got refresh report %+v", report)
	}
	if len(progress) != 9 {
		t.Fatalf("refresh progress events = %+v, want state, feed, apply, and save phase boundaries", progress)
	}
	wantInitialStages := []applicationcatalog.RefreshProgressStage{
		applicationcatalog.RefreshStateLoadStarted,
		applicationcatalog.RefreshStateLoadCompleted,
		applicationcatalog.RefreshFetchStarted,
		applicationcatalog.RefreshFeedCompleted,
		applicationcatalog.RefreshFeedCompleted,
	}
	for i, want := range wantInitialStages {
		if progress[i].Stage != want {
			t.Fatalf("refresh progress event %d = %+v, want stage %v", i, progress[i], want)
		}
	}
	wantPhases := []applicationcatalog.RefreshProgressStage{
		applicationcatalog.RefreshApplyStarted,
		applicationcatalog.RefreshApplyCompleted,
		applicationcatalog.RefreshSaveStarted,
		applicationcatalog.RefreshSaveCompleted,
	}
	for i, want := range wantPhases {
		if progress[i+5].Stage != want {
			t.Fatalf("refresh phase event %d = %+v, want stage %v", i+5, progress[i+5], want)
		}
	}
	if progress[1].Elapsed < 0 || progress[6].Elapsed < 0 || progress[8].Elapsed < 0 {
		t.Fatalf("refresh phase durations must be non-negative: %+v", progress)
	}
	got, err := repository.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Episodes) != 2 {
		t.Fatalf("got episodes %+v", got.Episodes)
	}
}

func TestRefreshFeedsPersistsSuccessfulResultsAndReportsFailures(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			http.Error(w, "failed", http.StatusInternalServerError)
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
	want := catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: server.URL + "/ok"}, {ID: 2, URL: server.URL + "/fail"}}, Episodes: []catalog.Episode{{FeedID: 1, GUID: "old"}}}
	if err := repository.Save(want); err != nil {
		t.Fatal(err)
	}
	var progress []applicationcatalog.RefreshProgress
	report, err := applicationcatalog.RefreshFeedsWithProgress(
		context.Background(), repository, rss.NewReader(server.Client()),
		[]applicationcatalog.RefreshRequest{{FeedID: 1}, {FeedID: 2}},
		func(event applicationcatalog.RefreshProgress) { progress = append(progress, event) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if report.Refreshed != 1 || len(report.Failures) != 1 || report.Failures[0].FeedID != 2 {
		t.Fatalf("got refresh report %+v", report)
	}
	var feedProgress []applicationcatalog.RefreshProgress
	for _, event := range progress {
		if event.Stage == applicationcatalog.RefreshFeedCompleted {
			feedProgress = append(feedProgress, event)
		}
	}
	if len(feedProgress) != 2 {
		t.Fatalf("feed refresh progress events = %+v, want one event per feed", feedProgress)
	}
	var reportedFailure bool
	for _, event := range feedProgress {
		if event.FeedID == 2 && event.Err != nil {
			reportedFailure = true
		}
	}
	if !reportedFailure {
		t.Fatalf("refresh progress did not report feed failure: %+v", progress)
	}
	if failureErr := report.FailureError(); failureErr == nil || !strings.Contains(failureErr.Error(), "refresh feed 2") {
		t.Fatalf("got failure error %v", failureErr)
	}
	got, err := repository.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Episodes) != 1 || got.Episodes[0].GUID != "new" {
		t.Fatalf("successful partial refresh was not persisted: %+v", got)
	}
}

func TestRefreshFeedsReportsCompletionBeforeSlowFeedsFinish(t *testing.T) {
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	reader := progressFeedReader{slowFeedID: 2, slowStarted: slowStarted, releaseSlow: releaseSlow}
	repository := &recordingRepository{state: catalog.Catalog{Feeds: []catalog.Feed{
		{ID: 1, Name: "one", URL: "https://example.com/one.xml"},
		{ID: 2, Name: "two", URL: "https://example.com/two.xml"},
	}}}
	events := make(chan applicationcatalog.RefreshProgress, 2)
	result := make(chan error, 1)
	go func() {
		_, err := applicationcatalog.RefreshFeedsWithProgress(
			context.Background(), repository, reader,
			[]applicationcatalog.RefreshRequest{{FeedID: 1}, {FeedID: 2}},
			func(event applicationcatalog.RefreshProgress) {
				if event.Stage == applicationcatalog.RefreshFeedCompleted {
					events <- event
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
	select {
	case event := <-events:
		if event.FeedID != 1 || event.Completed != 1 || event.Total != 2 || event.Err != nil {
			t.Fatalf("first refresh progress = %+v, want completed fast feed 1 of 2", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fast feed completion was not reported while the slow feed was blocked")
	}

	close(releaseSlow)
	select {
	case event := <-events:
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

func TestRefreshFeedsSkipsSaveForUnchangedStateButPersistsChanges(t *testing.T) {
	feed := catalog.Feed{ID: 1, Name: "News", URL: "https://example.com/news.xml", ETag: "etag", LastModified: "modified"}
	episode := catalog.Episode{
		FeedID: 1, GUID: "episode", Title: "Episode", Description: "Original description",
		Enclosure:   catalog.Enclosure{URL: "https://example.com/episode.mp3", Type: "audio/mpeg", Length: 5},
		PublishedAt: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC), Duration: 30,
	}
	secondEpisode := catalog.Episode{
		FeedID: 1, GUID: "episode-2", Title: "Episode 2", Description: "Second episode",
		Enclosure:   catalog.Enclosure{URL: "https://example.com/episode-2.mp3", Type: "audio/mpeg", Length: 7},
		PublishedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC), Duration: 45,
	}

	for _, test := range []struct {
		name      string
		response  applicationcatalog.FetchResult
		episodes  []catalog.Episode
		wantSaves int
	}{
		{
			name:      "unchanged feed and episodes",
			response:  applicationcatalog.FetchResult{ETag: feed.ETag, LastModified: feed.LastModified},
			episodes:  []catalog.Episode{secondEpisode, episode},
			wantSaves: 0,
		},
		{
			name:      "changed validator",
			response:  applicationcatalog.FetchResult{ETag: "new-etag", LastModified: feed.LastModified},
			episodes:  []catalog.Episode{secondEpisode, episode},
			wantSaves: 1,
		},
		{
			name:     "corrected episode description",
			response: applicationcatalog.FetchResult{ETag: feed.ETag, LastModified: feed.LastModified},
			episodes: []catalog.Episode{
				secondEpisode,
				{FeedID: episode.FeedID, GUID: episode.GUID, Title: episode.Title, Description: "Corrected description", Enclosure: episode.Enclosure, PublishedAt: episode.PublishedAt, Duration: episode.Duration},
			},
			wantSaves: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := &recordingRepository{state: catalog.Catalog{Feeds: []catalog.Feed{feed}, Episodes: []catalog.Episode{episode, secondEpisode}}}
			reader := fixedRefreshReader{response: test.response, episodes: test.episodes}
			var progress []applicationcatalog.RefreshProgress
			report, err := applicationcatalog.RefreshFeedsWithProgress(context.Background(), repository, reader, []applicationcatalog.RefreshRequest{{FeedID: 1}}, func(event applicationcatalog.RefreshProgress) {
				progress = append(progress, event)
			})
			if err != nil {
				t.Fatal(err)
			}
			if report.Refreshed != 1 || repository.saves != test.wantSaves {
				t.Fatalf("refresh report=%+v saves=%d, want one refreshed feed and %d saves", report, repository.saves, test.wantSaves)
			}
			wantSaveStage := applicationcatalog.RefreshSaveCompleted
			if test.wantSaves == 0 {
				wantSaveStage = applicationcatalog.RefreshSaveSkipped
			}
			for _, event := range progress {
				if event.Stage == applicationcatalog.RefreshSaveCompleted || event.Stage == applicationcatalog.RefreshSaveSkipped {
					if event.Stage != wantSaveStage {
						t.Fatalf("save progress stage = %v, want %v", event.Stage, wantSaveStage)
					}
					return
				}
			}
			t.Fatalf("refresh progress did not report save result: %+v", progress)
		})
	}
}

type progressFeedReader struct {
	slowFeedID  int64
	slowStarted chan struct{}
	releaseSlow <-chan struct{}
}

func (reader progressFeedReader) Fetch(ctx context.Context, feed catalog.Feed) (applicationcatalog.FetchResult, error) {
	if feed.ID == reader.slowFeedID {
		close(reader.slowStarted)
		select {
		case <-reader.releaseSlow:
		case <-ctx.Done():
			return applicationcatalog.FetchResult{}, ctx.Err()
		}
	}
	return applicationcatalog.FetchResult{Body: []byte("refresh")}, nil
}

func (progressFeedReader) Parse(_ applicationcatalog.FetchResult, feed catalog.Feed) (catalog.Feed, []catalog.Episode, error) {
	return feed, nil, nil
}

type recordingRepository struct {
	state catalog.Catalog
	saved bool
	saves int
}

func (r *recordingRepository) Load() (catalog.Catalog, error) { return r.state, nil }

func (r *recordingRepository) Save(state catalog.Catalog) error {
	r.saved = true
	r.saves++
	r.state = state
	return nil
}

func (r *recordingRepository) Close() error { return nil }
