package sqlitecatalog

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func BenchmarkSQLiteRepositorySaveWith23398Episodes(b *testing.B) {
	state := catalogWith23398Episodes()

	repository, err := NewSQLiteRepository(filepath.Join(b.TempDir(), "state.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer repository.Close()
	if err := repository.Save(state); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ReportMetric(float64(len(state.Episodes)), "episodes/op")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := repository.Save(state); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSQLiteRepositoryLoadWith23398Episodes(b *testing.B) {
	state := catalogWith23398Episodes()
	repository, err := NewSQLiteRepository(filepath.Join(b.TempDir(), "state.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer repository.Close()
	if err := repository.Save(state); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ReportMetric(float64(len(state.Episodes)), "episodes/op")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := repository.Load(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCatalogValidateWith23398Episodes(b *testing.B) {
	state := catalogWith23398Episodes()
	b.ReportAllocs()
	b.ReportMetric(float64(len(state.Episodes)), "episodes/op")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := state.Validate(); err != nil {
			b.Fatal(err)
		}
	}
}

func catalogWith23398Episodes() catalog.Catalog {
	const feedCount = 49
	const episodeCount = 23_398
	state := catalog.Catalog{
		Feeds:    make([]catalog.Feed, feedCount),
		Episodes: make([]catalog.Episode, episodeCount),
	}
	for i := 0; i < feedCount; i++ {
		id := int64(i + 1)
		state.Feeds[i] = catalog.Feed{ID: id, Name: fmt.Sprintf("feed-%d", id), URL: fmt.Sprintf("https://example.com/feed-%d.xml", id)}
	}
	for i := range state.Episodes {
		feedID := int64(i%feedCount + 1)
		state.Episodes[i] = catalog.Episode{
			FeedID:      feedID,
			GUID:        fmt.Sprintf("episode-%d", i),
			Title:       fmt.Sprintf("Episode %d", i),
			Enclosure:   catalog.Enclosure{URL: fmt.Sprintf("https://media.example.com/%d.mp3", i), Type: "audio/mpeg", Length: 1 << 20},
			PublishedAt: time.Unix(int64(i), 0).UTC(),
		}
	}
	return state
}
