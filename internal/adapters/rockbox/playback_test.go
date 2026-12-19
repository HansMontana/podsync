package rockbox

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestForEpisodesMatchesNormalizedDevicePaths(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "one", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	playedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	resolver := media.Resolver{2: "podcast"}
	states := ForEpisodesWithResolver([]catalog.Episode{current}, []Record{{Path: "/" + resolver.RelativePathFor(current), Known: true, PlayCount: 3, LastPlayed: playedAt}}, resolver)
	state := states[current.IdentityKey()]
	if !state.Known || !state.Played() || state.PlayCount != 3 || !state.LastPlayed.Equal(playedAt) {
		t.Fatalf("got playback state %+v", state)
	}
}

func TestForEpisodesMatchesManagedExtractedExtension(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "one", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	base := media.Resolver{2: "podcast"}
	sourcePath := base.SourcePathFor(current)
	actualPath := strings.TrimSuffix(sourcePath, ".mp3") + ".m4a"
	resolver := base.WithManagedPaths([]catalog.Episode{current}, []string{actualPath})
	state := ForEpisodesWithResolver([]catalog.Episode{current}, []Record{{Path: actualPath, Known: true, PlayCount: 1}}, resolver)[current.IdentityKey()]
	if !state.Known || !state.Played() {
		t.Fatalf("playback at extracted path was not matched: %+v", state)
	}
}

func TestForEpisodesPreservesSkippedState(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "one", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	resolver := media.Resolver{2: "podcast"}
	state := ForEpisodesWithResolver([]catalog.Episode{current}, []Record{{Path: "/" + resolver.RelativePathFor(current), Known: true, LogKnown: true, Skipped: true}}, resolver)[current.IdentityKey()]
	if !state.LogKnown || !state.Skipped || !state.Consumed() || state.Played() {
		t.Fatalf("got playback state %+v", state)
	}
}

func TestCompletedLogSessionSurvivesPartialReplayAcrossRotatedLogs(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "one", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	path := "/" + (media.Resolver{2: "podcast"}).RelativePathFor(current)
	completeLog, err := ParseLog(strings.NewReader("1700000000:60000:60000:" + path + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	partialLog, err := ParseLog(strings.NewReader("1700000100:15000:60000:" + path + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, records := range [][]Record{
		append(append([]Record(nil), completeLog...), partialLog...),
		append(append([]Record(nil), partialLog...), completeLog...),
	} {
		merged := PreferRecords(
			[]Record{{Path: path, Known: true, PlayCount: 3}},
			MergeRecords(records),
		)
		state := ForEpisodesWithResolver([]catalog.Episode{current}, merged, media.Resolver{2: "podcast"})[current.IdentityKey()]
		if !state.Played() || !state.Skipped || !state.LogCompleted {
			t.Fatalf("completed log evidence was lost: %+v", state)
		}
	}
}

func TestForEpisodesMatchesRockboxVolumePrefixedPaths(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "one", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	resolver := media.Resolver{2: "podcast"}
	states := ForEpisodesWithResolver([]catalog.Episode{current}, []Record{{Path: "/<HDD0>/" + resolver.RelativePathFor(current), Known: true, PlayCount: 1}}, resolver)
	state := states[current.IdentityKey()]
	if !state.Known || !state.Played() || state.PlayCount != 1 {
		t.Fatalf("got playback state %+v", state)
	}
}

func TestForEpisodesMatchesMetadataChangedPathByIdentityHash(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "one", Title: "Corrected title", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	previous := current
	previous.Title = "Original title"
	resolver := media.Resolver{2: "podcast"}
	state := ForEpisodesWithResolver([]catalog.Episode{current}, []Record{{Path: "/" + resolver.RelativePathFor(previous), Known: true, PlayCount: 2}}, resolver)[current.IdentityKey()]
	if !state.Known || !state.Played() || state.PlayCount != 2 {
		t.Fatalf("got playback state %+v", state)
	}
}

func TestForEpisodesDoesNotMatchChangedLogicalFeedPathByIdentityHash(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "one", Title: "Corrected title", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	previous := current
	previous.Title = "Original title"
	state := ForEpisodesWithResolver([]catalog.Episode{current}, []Record{{Path: "/" + (media.Resolver{2: "old-podcast"}).RelativePathFor(previous), Known: true, PlayCount: 2}}, media.Resolver{2: "podcast"})[current.IdentityKey()]
	if state.Known || state.Played() {
		t.Fatalf("got playback state %+v after logical-feed change", state)
	}
}

func TestForEpisodesMatchesUppercaseAndMixedCaseIdentityHashFallback(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "case-sensitive-hash", Title: "Current title", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	previous := current
	previous.Title = "Previous title"
	resolver := media.Resolver{2: "podcast"}
	path := resolver.RelativePathFor(previous)
	marker := strings.LastIndex(path, " -- ")
	hashAndExtension := path[marker+4:]
	hash := strings.TrimSuffix(hashAndExtension, ".mp3")
	if strings.ToUpper(hash) == hash {
		t.Fatal("fixture identity hash contains no hexadecimal letters")
	}
	for _, suffix := range []string{strings.ToUpper(hash), strings.ToUpper(hash[:3]) + strings.ToLower(hash[3:])} {
		t.Run(suffix, func(t *testing.T) {
			recordPath := path[:marker+4] + suffix + ".mp3"
			state := ForEpisodesWithResolver([]catalog.Episode{current}, []Record{{Path: recordPath, Known: true, PlayCount: 1}}, resolver)[current.IdentityKey()]
			if !state.Known || !state.Played() {
				t.Fatalf("uppercase/mixed-case hash fallback did not match: %+v", state)
			}
		})
	}
}

func TestForEpisodesKeepsHashFallbackEvidenceDirectoryScopedInEitherOrder(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "directory-isolation", Title: "Current title", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	previous := current
	previous.Title = "Previous title"
	resolver := media.Resolver{2: "podcast"}
	validPath := resolver.RelativePathFor(previous)
	otherDirectoryPath := strings.Replace(validPath, "Podcasts/podcast/", "Podcasts/other/", 1)
	valid := Record{Path: validPath, Known: true, PlayCount: 1, LogKnown: true, Skipped: true}
	other := Record{Path: otherDirectoryPath, Known: true, PlayCount: 8, LogKnown: true, LogCompleted: true}
	for _, records := range [][]Record{{valid, other}, {other, valid}} {
		state := ForEpisodesWithResolver([]catalog.Episode{current}, records, resolver)[current.IdentityKey()]
		if !state.Known || state.PlayCount != 1 || !state.Consumed() || state.Played() {
			t.Fatalf("cross-directory evidence affected state: %+v", state)
		}
	}
}

func TestForEpisodesMatchesHashFallbackThroughCommittedManagedPath(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "managed-hash-case", Title: "Current title", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	committed := current
	committed.Title = "Committed title"
	base := media.Resolver{2: "podcast"}
	managedPath := base.RelativePathFor(committed)
	marker := strings.LastIndex(managedPath, " -- ")
	hash := strings.TrimSuffix(managedPath[marker+4:], ".mp3")
	if strings.ToUpper(hash) == hash {
		t.Fatal("fixture identity hash contains no hexadecimal letters")
	}
	managedPath = managedPath[:marker+4] + strings.ToUpper(hash) + ".mp3"
	resolver := base.WithManagedPaths([]catalog.Episode{current}, []string{managedPath})
	previousRecordPath := strings.Replace(managedPath, "Committed title", "Older title", 1)
	state := ForEpisodesWithResolver([]catalog.Episode{current}, []Record{{Path: previousRecordPath, Known: true, PlayCount: 1}}, resolver)[current.IdentityKey()]
	if !state.Known || !state.Played() {
		t.Fatalf("uppercase hash fallback did not resolve committed managed path: %+v", state)
	}
}

func TestForEpisodesTreatsMissingRecordsAsUnplayed(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "one", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	state := ForEpisodesWithResolver([]catalog.Episode{current}, nil, media.Resolver{2: "podcast"})[current.IdentityKey()]
	if state.Known || state.Played() {
		t.Fatalf("got playback state %+v", state)
	}
}

func TestForEpisodesDoesNotTrustUnknownRecords(t *testing.T) {
	current := catalog.Episode{FeedID: 2, GUID: "one", Enclosure: catalog.Enclosure{URL: "https://example.com/one.mp3", Type: "audio/mpeg"}}
	resolver := media.Resolver{2: "podcast"}
	state := ForEpisodesWithResolver([]catalog.Episode{current}, []Record{{Path: "/" + resolver.RelativePathFor(current), PlayCount: 4}}, resolver)[current.IdentityKey()]
	if state.Known || state.Played() {
		t.Fatalf("got playback state %+v", state)
	}
}

func TestMergeRecordsIgnoresUnknownCounts(t *testing.T) {
	records := MergeRecords([]Record{
		{Path: "/Podcasts/episode.mp3", PlayCount: 7},
		{Path: "/Podcasts/episode.mp3", Known: true, PlayCount: 2},
	})
	if len(records) != 1 || records[0].PlayCount != 2 {
		t.Fatalf("got records %+v", records)
	}
}

func TestPreferRecordsUsesFallbackForMissingPaths(t *testing.T) {
	primary := []Record{{Path: "/Podcasts/one.mp3", Known: true, PlayCount: 2}}
	fallback := []Record{
		{Path: "/Podcasts/one.mp3", Known: true, PlayCount: 9, LogKnown: true, LogCompleted: true},
		{Path: "/Podcasts/two.mp3", Known: true, PlayCount: 1, LogKnown: true, LogCompleted: true},
	}
	got := PreferRecords(primary, fallback)
	if len(got) != 2 {
		t.Fatalf("got records %+v", got)
	}
	for _, record := range got {
		if normalizePath(record.Path) == "Podcasts/one.mp3" && record.PlayCount != 2 {
			t.Fatalf("fallback replaced primary record: %+v", got)
		}
	}
	if normalizePath(got[1].Path) != "Podcasts/two.mp3" {
		t.Fatalf("got records %+v", got)
	}
}

func TestParseLogAggregatesRockboxPlaybackEntries(t *testing.T) {
	log := `# Started Ver. 4.x
	1700000000:18000:20000:/Podcasts/podcast/episode.mp3
	1700000100:18000:20000:/Podcasts/podcast/episode.mp3
malformed
`
	records, err := ParseLog(strings.NewReader(log))
	if err != nil {
		t.Fatalf("ParseLog() returned error: %v", err)
	}
	if len(records) != 1 || records[0].PlayCount != 2 {
		t.Fatalf("got records %+v", records)
	}
	if records[0].LastPlayed.Unix() != 1700000100 {
		t.Fatalf("got last played %v", records[0].LastPlayed)
	}
}

func TestParseLogAcceptsRockboxVolumePrefixedPaths(t *testing.T) {
	log := "1700000000:18000:20000:/<HDD0>/Podcasts/podcast/episode.mp3\n"
	records, err := ParseLog(strings.NewReader(log))
	if err != nil {
		t.Fatalf("ParseLog() returned error: %v", err)
	}
	if len(records) != 1 || records[0].PlayCount != 1 || !records[0].LogKnown || !records[0].LogCompleted {
		t.Fatalf("got records %+v", records)
	}
}

func TestParseLogKeepsPartialAndRejectsMalformedPlayback(t *testing.T) {
	log := "1700000000:17999:20000:/Podcasts/podcast/episode.mp3\n1700000000:20001:20000:/Podcasts/podcast/episode.mp3\n"
	records, err := ParseLog(strings.NewReader(log))
	if err != nil || len(records) != 1 || !records[0].LogKnown || records[0].LogCompleted || !records[0].Skipped {
		t.Fatalf("got records %+v, error %v", records, err)
	}
}

func TestParseLogClassifiesNinetyPercentCompletion(t *testing.T) {
	log := "1700000000:8999:10000:/Podcasts/podcast/short.mp3\n" +
		"1700000001:9000:10000:/Podcasts/podcast/exact.mp3\n" +
		"1700000002:10000:10000:/Podcasts/podcast/full.mp3\n"
	records, err := ParseLog(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 {
		t.Fatalf("got records %+v", records)
	}
	for _, record := range records {
		if strings.HasSuffix(record.Path, "short.mp3") {
			if !record.LogKnown || record.LogCompleted || !record.Skipped || record.PlayCount != 0 {
				t.Fatalf("did not classify sub-90%% playback as skipped: %+v", record)
			}
		} else if !record.LogKnown || !record.LogCompleted || record.Skipped || record.PlayCount != 1 {
			t.Fatalf("misclassified completed playback: %+v", record)
		}
	}
}

func TestPreferRecordsKeepsPlayedLogEvidence(t *testing.T) {
	got := PreferRecords(
		[]Record{{Path: "/Podcasts/one.mp3", Known: true}},
		[]Record{{Path: "/Podcasts/one.mp3", Known: true, PlayCount: 1, LogKnown: true, LogCompleted: true}},
	)
	if len(got) != 1 || got[0].PlayCount != 1 || !got[0].LogKnown || !got[0].LogCompleted {
		t.Fatalf("got records %+v", got)
	}
}

func TestTagCacheCountAndPartialPlaybackLogRemainSeparateEvidence(t *testing.T) {
	current := catalog.Episode{
		FeedID:    2,
		GUID:      "partial",
		Enclosure: catalog.Enclosure{URL: "https://example.com/partial.mp3", Type: "audio/mpeg"},
	}
	resolver := media.Resolver{2: "podcast"}
	devicePath := "/" + resolver.RelativePathFor(current)
	partialLog, err := ParseLog(strings.NewReader("1700000000:15000:60000:" + devicePath + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(partialLog) != 1 || !partialLog[0].Skipped || partialLog[0].PlayCount != 0 {
		t.Fatalf("partial playback log = %+v", partialLog)
	}

	// Rockbox runtime-data handling can increment TagCache playcount for a
	// partial track finish, independently of the elapsed-time log record.
	merged := PreferRecords(
		[]Record{{Path: devicePath, Known: true, PlayCount: 1}},
		partialLog,
	)
	state := ForEpisodesWithResolver([]catalog.Episode{current}, merged, resolver)[current.IdentityKey()]
	if state.Played() || !state.LogKnown || state.LogCompleted || !state.Skipped || !state.Consumed() || state.PlayCount != 1 {
		t.Fatalf("combined TagCache/log playback state = %+v", state)
	}
}

func TestPreferRecordsKeepsFallbackLastPlayedTimestamp(t *testing.T) {
	playedAt := time.Date(2026, 9, 23, 12, 0, 0, 0, time.UTC)
	got := PreferRecords(
		[]Record{{Path: "/Podcasts/one.mp3", Known: true, PlayCount: 2}},
		[]Record{{Path: "/Podcasts/one.mp3", Known: true, PlayCount: 1, LastPlayed: playedAt, LogKnown: true, LogCompleted: true}},
	)
	if len(got) != 1 || got[0].PlayCount != 2 || !got[0].LastPlayed.Equal(playedAt) {
		t.Fatalf("got records %+v", got)
	}
}

func TestParseLogSkipsOversizedLineAndContinues(t *testing.T) {
	log := strings.Repeat("x", 1<<20+1) + "\n" + fmt.Sprintf("1700000000:9000:10000:/Podcasts/podcast/episode.mp3\n")
	records, err := ParseLog(strings.NewReader(log))
	if err != nil {
		t.Fatalf("ParseLog() returned error: %v", err)
	}
	if len(records) != 1 || records[0].PlayCount != 1 {
		t.Fatalf("got records %+v", records)
	}
}
