package curation

import (
	"fmt"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func BenchmarkFeedForSyncWith23398Episodes(b *testing.B) {
	const feedCount = 49
	const episodeCount = 23_398
	cfg := Config{
		Sources: make([]SourceFeed, feedCount),
		Feeds:   []LogicalFeed{{ID: "feed-main", Source: "source-1", Order: NewestFirst, Limit: 10, UnplayedOnly: true}},
	}
	current := catalog.Catalog{
		Feeds:    make([]catalog.Feed, feedCount),
		Episodes: make([]catalog.Episode, episodeCount),
	}
	for i := 0; i < feedCount; i++ {
		id := fmt.Sprintf("%d", i+1)
		url := "https://example.com/feed-" + id + ".xml"
		cfg.Sources[i] = SourceFeed{ID: "source-" + id, URL: url}
		current.Feeds[i] = catalog.Feed{ID: int64(i + 1), Name: id, URL: url}
	}
	for i := range current.Episodes {
		feedID := int64(i%feedCount + 1)
		current.Episodes[i] = catalog.Episode{
			FeedID:      feedID,
			GUID:        fmt.Sprintf("episode-%d", i),
			Title:       "Episode",
			PublishedAt: time.Unix(int64(i), 0).UTC(),
		}
	}
	b.ReportAllocs()
	b.ReportMetric(float64(len(current.Episodes)), "episodes/op")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		selected, err := FeedForSync(cfg, current, "feed-main", nil, false)
		if err != nil {
			b.Fatal(err)
		}
		if len(selected) != 10 {
			b.Fatalf("selected %d episodes, want 10", len(selected))
		}
	}
}
