package catalog_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestRefreshFeedsSkipsSaveForUnchangedStateButPersistsChanges(t *testing.T) {
	feed := catalog.Feed{ID: 1, Name: "News", URL: "https://example.com/news.xml", ETag: "etag", LastModified: "modified"}
	episode := catalog.Episode{
		FeedID: 1, GUID: "episode", Title: "Episode", Author: "Original author", Description: "Original description",
		Enclosure:   catalog.Enclosure{URL: "https://example.com/episode.mp3", Type: "audio/mpeg", Length: 5},
		PublishedAt: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC), Duration: 30,
	}
	secondEpisode := catalog.Episode{
		FeedID: 1, GUID: "episode-2", Title: "Episode 2", Description: "Second episode",
		Enclosure:   catalog.Enclosure{URL: "https://example.com/episode-2.mp3", Type: "audio/mpeg", Length: 7},
		PublishedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC), Duration: 45,
	}
	changedFeedName := feed
	changedFeedName.Name = "Updated news"
	changedFeedURL := feed
	changedFeedURL.URL = "https://example.com/updated-news.xml"
	changedEpisodeGUID := episode
	changedEpisodeGUID.GUID = "episode-reissued"
	changedEpisodeTitle := episode
	changedEpisodeTitle.Title = "Updated episode"
	changedEpisodeAuthor := episode
	changedEpisodeAuthor.Author = "Updated author"
	changedEpisodeDescription := episode
	changedEpisodeDescription.Description = "Corrected description"
	changedEnclosureURL := episode
	changedEnclosureURL.Enclosure.URL = "https://example.com/updated-episode.mp3"
	changedEnclosureType := episode
	changedEnclosureType.Enclosure.Type = "audio/mpeg3"
	changedEnclosureLength := episode
	changedEnclosureLength.Enclosure.Length++
	changedPublishedAt := episode
	changedPublishedAt.PublishedAt = changedPublishedAt.PublishedAt.Add(time.Second)
	changedDuration := episode
	changedDuration.Duration++
	equivalentTimeZoneEpisode := episode
	equivalentTimeZoneEpisode.PublishedAt = episode.PublishedAt.In(time.FixedZone("UTC+02", 2*60*60))

	for _, test := range []struct {
		name         string
		parsedFeed   *catalog.Feed
		etag         string
		lastModified string
		episodes     []catalog.Episode
		wantSaves    int
	}{
		{
			name:      "reordered episodes",
			episodes:  []catalog.Episode{secondEpisode, episode},
			wantSaves: 0,
		},
		{
			name:      "equivalent publication instant in another time zone",
			episodes:  []catalog.Episode{equivalentTimeZoneEpisode, secondEpisode},
			wantSaves: 0,
		},
		{
			name:       "feed name",
			parsedFeed: &changedFeedName,
			episodes:   []catalog.Episode{episode, secondEpisode},
			wantSaves:  1,
		},
		{
			name:       "feed URL",
			parsedFeed: &changedFeedURL,
			episodes:   []catalog.Episode{episode, secondEpisode},
			wantSaves:  1,
		},
		{
			name:      "feed ETag",
			etag:      "new-etag",
			episodes:  []catalog.Episode{episode, secondEpisode},
			wantSaves: 1,
		},
		{
			name:         "feed Last-Modified",
			lastModified: "new-modified",
			episodes:     []catalog.Episode{episode, secondEpisode},
			wantSaves:    1,
		},
		{
			name:      "episode GUID",
			episodes:  []catalog.Episode{changedEpisodeGUID, secondEpisode},
			wantSaves: 1,
		},
		{
			name:      "episode title",
			episodes:  []catalog.Episode{changedEpisodeTitle, secondEpisode},
			wantSaves: 1,
		},
		{
			name:      "episode author",
			episodes:  []catalog.Episode{changedEpisodeAuthor, secondEpisode},
			wantSaves: 1,
		},
		{
			name:      "episode description",
			episodes:  []catalog.Episode{changedEpisodeDescription, secondEpisode},
			wantSaves: 1,
		},
		{
			name:      "enclosure URL",
			episodes:  []catalog.Episode{changedEnclosureURL, secondEpisode},
			wantSaves: 1,
		},
		{
			name:      "enclosure type",
			episodes:  []catalog.Episode{changedEnclosureType, secondEpisode},
			wantSaves: 1,
		},
		{
			name:      "enclosure length",
			episodes:  []catalog.Episode{changedEnclosureLength, secondEpisode},
			wantSaves: 1,
		},
		{
			name:      "publication time",
			episodes:  []catalog.Episode{changedPublishedAt, secondEpisode},
			wantSaves: 1,
		},
		{
			name:      "episode duration",
			episodes:  []catalog.Episode{changedDuration, secondEpisode},
			wantSaves: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := &recordingRepository{state: catalog.Catalog{Feeds: []catalog.Feed{feed}, Episodes: []catalog.Episode{episode, secondEpisode}}}
			response := applicationcatalog.FetchResult{ETag: feed.ETag, LastModified: feed.LastModified}
			if test.etag != "" {
				response.ETag = test.etag
			}
			if test.lastModified != "" {
				response.LastModified = test.lastModified
			}
			reader := fixedRefreshReader{response: response, parsedFeed: test.parsedFeed, episodes: test.episodes}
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
			reportedSaveResult := false
			for _, event := range progress {
				if event.Stage == applicationcatalog.RefreshSaveCompleted || event.Stage == applicationcatalog.RefreshSaveSkipped {
					if event.Stage != wantSaveStage {
						t.Fatalf("save progress stage = %v, want %v", event.Stage, wantSaveStage)
					}
					reportedSaveResult = true
					break
				}
			}
			if !reportedSaveResult {
				t.Fatalf("refresh progress did not report save result: %+v", progress)
			}

			wantState := catalog.Catalog{Feeds: []catalog.Feed{feed}, Episodes: []catalog.Episode{episode, secondEpisode}}
			if test.wantSaves > 0 {
				if test.parsedFeed != nil {
					wantState.Feeds[0] = *test.parsedFeed
				}
				wantState.Feeds[0].ETag = response.ETag
				wantState.Feeds[0].LastModified = response.LastModified
				wantState.Episodes = test.episodes
			}
			if !reflect.DeepEqual(repository.state, wantState) {
				t.Fatalf("catalog after refresh = %+v, want %+v", repository.state, wantState)
			}
		})
	}
}
