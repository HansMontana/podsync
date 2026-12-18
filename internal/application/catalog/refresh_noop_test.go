package catalog_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func BenchmarkRefreshFeedsUnchangedWith23398Episodes(b *testing.B) {
	const episodeCount = 23_398
	feed := catalog.Feed{ID: 1, Name: "benchmark", URL: "https://example.com/feed.xml", ETag: "stable"}
	state := catalog.Catalog{Feeds: []catalog.Feed{feed}, Episodes: make([]catalog.Episode, episodeCount)}
	for i := range state.Episodes {
		state.Episodes[i] = catalog.Episode{
			FeedID: 1, GUID: fmt.Sprintf("episode-%d", i), Title: fmt.Sprintf("Episode %d", i),
			Enclosure:   catalog.Enclosure{URL: fmt.Sprintf("https://example.com/%d.mp3", i), Type: "audio/mpeg", Length: 1 << 20},
			PublishedAt: time.Unix(int64(i), 0).UTC(),
		}
	}
	repository, err := sqlitecatalog.NewSQLiteRepository(filepath.Join(b.TempDir(), "state.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer repository.Close()
	if err := repository.Save(state); err != nil {
		b.Fatal(err)
	}
	reader := fixedRefreshReader{response: applicationcatalog.FetchResult{ETag: feed.ETag}, episodes: state.Episodes}
	request := []applicationcatalog.RefreshRequest{{FeedID: feed.ID}}
	b.ReportAllocs()
	b.ReportMetric(float64(episodeCount), "episodes/op")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := applicationcatalog.RefreshFeeds(context.Background(), repository, reader, request); err != nil {
			b.Fatal(err)
		}
	}
}

type fixedRefreshReader struct {
	response   applicationcatalog.FetchResult
	parsedFeed *catalog.Feed
	episodes   []catalog.Episode
}

func (reader fixedRefreshReader) Fetch(context.Context, catalog.Feed) (applicationcatalog.FetchResult, error) {
	return reader.response, nil
}

func (reader fixedRefreshReader) Parse(_ applicationcatalog.FetchResult, feed catalog.Feed) (catalog.Feed, []catalog.Episode, error) {
	if reader.parsedFeed != nil {
		feed = *reader.parsedFeed
	}
	return feed, reader.episodes, nil
}
