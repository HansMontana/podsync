package catalog_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/rss"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestRefreshFeedsReturnsParentCancellation(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("canceled refresh made an HTTP request")
	}))
	defer server.Close()
	repository, err := sqlitecatalog.NewSQLiteRepository(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	want := catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: server.URL}}, Episodes: []catalog.Episode{{FeedID: 1, GUID: "old"}}}
	if err := repository.Save(want); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := applicationcatalog.RefreshFeeds(ctx, repository, rss.NewReader(server.Client()), []applicationcatalog.RefreshRequest{{FeedID: 1}}); err == nil {
		t.Fatal("canceled RefreshFeeds returned nil")
	}
	got, err := repository.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Episodes) != 1 || got.Episodes[0].GUID != "old" {
		t.Fatalf("canceled refresh changed state: %+v", got)
	}
}

func TestRefreshFeedCancellationDuringParseDoesNotSave(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	repository := &recordingRepository{state: catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, URL: "https://example.com/feed.xml"}}}}
	reader := cancelingReader{cancel: cancel}

	err := applicationcatalog.RefreshFeed(ctx, repository, reader, 1)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RefreshFeed() error = %v, want cancellation", err)
	}
	if repository.saved {
		t.Fatal("RefreshFeed() saved state after cancellation")
	}
}

type cancelingReader struct {
	cancel context.CancelFunc
}

func (r cancelingReader) Fetch(context.Context, catalog.Feed) (applicationcatalog.FetchResult, error) {
	return applicationcatalog.FetchResult{Body: []byte("unused")}, nil
}

func (r cancelingReader) Parse(_ applicationcatalog.FetchResult, feed catalog.Feed) (catalog.Feed, []catalog.Episode, error) {
	r.cancel()
	return feed, []catalog.Episode{{FeedID: feed.ID, GUID: "episode"}}, nil
}
