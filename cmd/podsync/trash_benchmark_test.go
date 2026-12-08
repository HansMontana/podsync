package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func BenchmarkPlanTrashWith23398CatalogEpisodesAnd1250ManagedFiles(b *testing.B) {
	const feedCount = 49
	const episodeCount = 23_398
	const managedCount = 1_250
	root := b.TempDir()
	resolver := media.Resolver{}
	feeds := make([]catalog.Feed, feedCount)
	for i := range feeds {
		feedID := int64(i + 1)
		feedName := fmt.Sprintf("podcast-%d", feedID)
		resolver[feedID] = feedName
		feeds[i] = catalog.Feed{ID: feedID, Name: feedName, URL: fmt.Sprintf("https://example.com/%s.xml", feedName)}
	}
	episodes := make([]catalog.Episode, episodeCount)
	managed := make([]string, 0, managedCount)
	for i := range episodes {
		feedID := int64(i%feedCount + 1)
		episodes[i] = trashTestEpisode(feedID, fmt.Sprintf("episode-%d", i), fmt.Sprintf("Episode %d", i), time.Unix(int64(i), 0).UTC())
		if i >= managedCount {
			continue
		}
		relative := resolver.RelativePathFor(episodes[i])
		managed = append(managed, relative)
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("audio"), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	current := catalog.Catalog{Feeds: feeds, Episodes: episodes}
	config := &curation.TrashConfig{Title: "Trash", Limit: 100}
	deviceFiles := devicefs.New()
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	b.ReportMetric(episodeCount, "catalog-episodes/op")
	b.ReportMetric(managedCount, "managed-files/op")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		plan, err := planTrash(root, config, current, nil, devicefs.TrashState{}, managed, resolver, deviceFiles, now)
		if err != nil {
			b.Fatal(err)
		}
		if len(plan.state.Entries) != config.Limit {
			b.Fatalf("planned %d Trash entries, want %d", len(plan.state.Entries), config.Limit)
		}
	}
}
