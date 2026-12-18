package catalog

import (
	"testing"
	"time"

	domaincatalog "github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestSameCatalogDetectsEveryPersistedField(t *testing.T) {
	original := domaincatalog.Catalog{
		Feeds: []domaincatalog.Feed{{ID: 1, Name: "News", URL: "https://example.com/news.xml", ETag: "etag", LastModified: "modified"}},
		Episodes: []domaincatalog.Episode{{
			FeedID: 1, GUID: "episode", Title: "Episode", Author: "Author", Description: "Description",
			Enclosure:   domaincatalog.Enclosure{URL: "https://example.com/episode.mp3", Type: "audio/mpeg", Length: 5},
			PublishedAt: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC), Duration: 30,
		}},
	}

	for _, test := range []struct {
		name   string
		change func(*domaincatalog.Catalog)
	}{
		{name: "feed ID", change: func(state *domaincatalog.Catalog) { state.Feeds[0].ID++ }},
		{name: "feed name", change: func(state *domaincatalog.Catalog) { state.Feeds[0].Name += " updated" }},
		{name: "feed URL", change: func(state *domaincatalog.Catalog) { state.Feeds[0].URL = "https://example.com/updated.xml" }},
		{name: "feed ETag", change: func(state *domaincatalog.Catalog) { state.Feeds[0].ETag += " updated" }},
		{name: "feed Last-Modified", change: func(state *domaincatalog.Catalog) { state.Feeds[0].LastModified += " updated" }},
		{name: "episode feed ID", change: func(state *domaincatalog.Catalog) { state.Episodes[0].FeedID++ }},
		{name: "episode GUID", change: func(state *domaincatalog.Catalog) { state.Episodes[0].GUID += " updated" }},
		{name: "episode title", change: func(state *domaincatalog.Catalog) { state.Episodes[0].Title += " updated" }},
		{name: "episode author", change: func(state *domaincatalog.Catalog) { state.Episodes[0].Author += " updated" }},
		{name: "episode description", change: func(state *domaincatalog.Catalog) { state.Episodes[0].Description += " updated" }},
		{name: "enclosure URL", change: func(state *domaincatalog.Catalog) { state.Episodes[0].Enclosure.URL += "?updated" }},
		{name: "enclosure type", change: func(state *domaincatalog.Catalog) { state.Episodes[0].Enclosure.Type += "-updated" }},
		{name: "enclosure length", change: func(state *domaincatalog.Catalog) { state.Episodes[0].Enclosure.Length++ }},
		{name: "publication time", change: func(state *domaincatalog.Catalog) {
			state.Episodes[0].PublishedAt = state.Episodes[0].PublishedAt.Add(time.Second)
		}},
		{name: "episode duration", change: func(state *domaincatalog.Catalog) { state.Episodes[0].Duration++ }},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := domaincatalog.Catalog{
				Feeds:    append([]domaincatalog.Feed(nil), original.Feeds...),
				Episodes: append([]domaincatalog.Episode(nil), original.Episodes...),
			}
			test.change(&changed)
			if sameCatalog(original, changed) {
				t.Fatalf("sameCatalog() considered changed %s equal", test.name)
			}
		})
	}
}
