package main

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestPreparationReportSeparatesCacheCandidatesFromCompletedSources(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 2, map[int64]string{1: "News"}, false)
	deviceEpisode := catalog.Episode{FeedID: 1, GUID: "device"}
	cacheEpisode := catalog.Episode{FeedID: 1, GUID: "cache"}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Total: 2})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Completed: 1, Total: 2, Episode: deviceEpisode})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Completed: 2, Total: 2, Episode: cacheEpisode})
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationCompared,
		Total:   2,
		Summary: applicationdevice.PreparationSummary{OnDevice: 1, CacheCandidates: 1},
	})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 2})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadCompleted, Episode: cacheEpisode, Action: applicationdevice.PreparationCache})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquired, Episode: cacheEpisode, Action: applicationdevice.PreparationCache, Source: deviceport.MediaSourceNetwork})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: deviceEpisode, Action: applicationdevice.PreparationOnDevice, Completed: 1, Total: 2})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: cacheEpisode, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork, Completed: 2, Total: 2})
	report.Finish(nil)

	for _, want := range []string{
		"Comparing episodes: 1/2 (50%)",
		"Comparing episodes: 2/2 (100%)",
		"Download (miss) 1/1: News: cache",
		"Cache candidates: 1",
		"Cache candidates: 1 episode",
		"Cache retrievals: 0 operations",
		"Network candidates: 0 episodes",
		"Network downloads: 1 operation",
		"Cache fallbacks: 1 operation",
		"Prepared episodes: 2/2",
		"Episodes on device: 1",
		"Prepared from downloads: 1",
	} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("preparation report does not include %q:\n%s", want, output.String())
		}
	}
	if got := maximumExpandedLineWidth(output.String()); got > 80 {
		t.Fatalf("preparation summary is %d columns wide, max is 80:\n%s", got, output.String())
	}
}

func TestPreparationReportExplainsSyncWithoutMediaRetrieval(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 1, nil, false)
	episode := catalog.Episode{FeedID: 1, GUID: "already-on-device"}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Completed: 1, Total: 1, Episode: episode})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationCompared, Total: 1, Summary: applicationdevice.PreparationSummary{OnDevice: 1}})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 1})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: episode, Action: applicationdevice.PreparationOnDevice, Completed: 1, Total: 1})
	report.Finish(nil)

	if !strings.Contains(output.String(), "No media retrieval required") || !strings.Contains(output.String(), "Prepared episodes: 1/1") || !strings.Contains(output.String(), "On-device episodes: 1") {
		t.Fatalf("no-retrieval report is unclear:\n%s", output.String())
	}
}

func TestPreparationReportTracksSharedAcquisitionAndProcessingPhases(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 3, nil, false)
	first := catalog.Episode{FeedID: 1, GUID: "first", Title: "First"}
	second := catalog.Episode{FeedID: 1, GUID: "second", Title: "Second"}
	third := catalog.Episode{FeedID: 1, GUID: "third", Title: "Third"}
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCompared, Total: 3,
		Summary: applicationdevice.PreparationSummary{DownloadsNeeded: 2, CacheCandidates: 1},
	})
	for _, episode := range []catalog.Episode{first, second, third} {
		report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionQueued, Episode: episode})
	}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquisitionStarted, Episode: first})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadStarted, Episode: first})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationCacheRetrievalStarted, Episode: second})
	if len(report.activeDownloads) != 1 || len(report.activeCache) != 1 {
		t.Fatalf("active retrieval phases: downloads=%d cache=%d", len(report.activeDownloads), len(report.activeCache))
	}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadCompleted, Episode: first})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationCacheRetrievalCompleted, Episode: second})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquired, Episode: first, Source: deviceport.MediaSourceNetwork})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquired, Episode: second, Source: deviceport.MediaSourceCache})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquired, Episode: third, Source: deviceport.MediaSourceNetwork, SharedAcquisition: true})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingQueued, Episode: first})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingStarted, Episode: first})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingCompleted, Episode: first})
	for _, episode := range []catalog.Episode{first, second, third} {
		report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: episode, Action: applicationdevice.PreparationDownload})
	}
	report.Finish(nil)

	for _, want := range []string{
		"Download 1/3: First",
		"Cache 2/3: Second",
		"Shared media 3/3: Third",
		"Cache retrievals: 1 operation",
		"Network downloads: 1 operation",
		"Shared-media reuse: 1 episode",
		"Prepared episodes: 3/3",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("preparation report does not include %q:\n%s", want, output.String())
		}
	}
	if len(report.waiting) != 0 || len(report.waitingProcessing) != 0 || len(report.activeAcquisitions) != 0 || len(report.activeDownloads) != 0 || len(report.activeCache) != 0 || len(report.activeProcessing) != 0 {
		t.Fatalf("outstanding report phases: waiting=%d acquiring=%d downloads=%d cache=%d processing-waiting=%d processing=%d", len(report.waiting), len(report.activeAcquisitions), len(report.activeDownloads), len(report.activeCache), len(report.waitingProcessing), len(report.activeProcessing))
	}
}

func TestPreparationReportCountsProcessedEpisodesAndOperationsSeparately(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 1, nil, false)
	episode := catalog.Episode{FeedID: 1, GUID: "video-mp3", Title: "Video episode"}
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCompared, Total: 1,
		Summary: applicationdevice.PreparationSummary{DownloadsNeeded: 1},
	})
	for _, operation := range []applicationdevice.ProcessingOperation{
		applicationdevice.ProcessingExtractAudio,
		applicationdevice.ProcessingNormalizeMP3,
	} {
		report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingQueued, Episode: episode, Operation: operation})
		report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingStarted, Episode: episode, Operation: operation})
		report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationProcessingCompleted, Episode: episode, Operation: operation})
	}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: episode, Action: applicationdevice.PreparationDownload})
	report.Finish(nil)

	for _, want := range []string{
		"Episodes with required processing completed: 1",
		"Processing operations completed: 2",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("processing summary does not contain %q:\n%s", want, output.String())
		}
	}
}

func TestPreparationReportCountsFailedAndUnattemptedEpisodes(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 3, nil, false)
	first := catalog.Episode{FeedID: 1, GUID: "first"}
	second := catalog.Episode{FeedID: 1, GUID: "second"}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationCompared, Total: 3, Summary: applicationdevice.PreparationSummary{DownloadsNeeded: 3}})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 3})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationDownloadCompleted, Episode: first})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquired, Episode: first, Source: deviceport.MediaSourceNetwork})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: first, Action: applicationdevice.PreparationDownload, Completed: 1, Total: 3})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeFailed, Episode: second, Err: errors.New("synthetic failure")})
	report.Finish(errors.New("synthetic failure"))

	for _, want := range []string{
		"Prepared episodes: 1/3",
		"Failed episodes: 1",
		"Episodes without a final outcome: 1",
		"Skipped episodes: 0",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("preparation failure report does not include %q:\n%s", want, output.String())
		}
	}
	if got := maximumExpandedLineWidth(output.String()); got > 80 {
		t.Fatalf("preparation failure summary is %d columns wide, max is 80:\n%s", got, output.String())
	}
}

func TestPreparationReportUsesAuthoritativeEpisodeSyncResultForFailureLabels(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 1, map[int64]string{1: "News"}, false)
	episode := catalog.Episode{FeedID: 1, GUID: "unavailable", Title: "Unavailable"}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationCompared, Total: 1, Summary: applicationdevice.PreparationSummary{DownloadsNeeded: 1}})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 1})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeSkipped, Episode: episode, Err: errors.New("unexpected EOF")})
	report.RecordEpisodeSyncResult(applicationdevice.EpisodeSyncResult{
		Skipped: 1,
		Failures: []applicationdevice.EpisodeFailure{
			{Episode: episode, Err: errors.New("unexpected EOF")},
		},
	})
	report.Finish(nil)

	for _, want := range []string{"Episode-local failures: 1", "Episodes unavailable: 1 episode"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("preparation report does not include %q:\n%s", want, output.String())
		}
	}
	if strings.Contains(output.String(), "Skipped episodes: 1") {
		t.Fatalf("authoritative episode result was not used for the summary:\n%s", output.String())
	}
}

func TestPreparationReportSeparatesPreservedFromUnavailableEpisodes(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 2, nil, false)
	preserved := catalog.Episode{FeedID: 1, GUID: "preserved", Title: "Playable"}
	unavailable := catalog.Episode{FeedID: 1, GUID: "unavailable", Title: "Missing"}
	report.RecordEpisodeSyncResult(applicationdevice.EpisodeSyncResult{
		Skipped:   2,
		Preserved: 1,
		Failures: []applicationdevice.EpisodeFailure{
			{Episode: preserved, Err: errors.New("HTTP 503"), Preserved: true},
			{Episode: unavailable, Err: errors.New("HTTP 404")},
		},
	})
	report.logOutcomeSummary(report.logger.Info)

	for _, want := range []string{
		"Existing media preserved: 1 episode",
		"Episodes unavailable: 1 episode",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("episode sync result report omitted %q:\n%s", want, output.String())
		}
	}
	if strings.Contains(output.String(), "Episodes unavailable: 2 episodes") {
		t.Fatalf("preserved media was counted as unavailable:\n%s", output.String())
	}
}

func TestPreparationReportMarksPartialEpisodeFailureAsStopped(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 2, nil, false)
	failedEpisode := catalog.Episode{FeedID: 1, GUID: "unavailable", Title: "Unavailable"}
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCompared, Total: 2,
		Summary: applicationdevice.PreparationSummary{DownloadsNeeded: 2},
	})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 2})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationEpisodeSkipped, Episode: failedEpisode,
		Err: errors.New("network unavailable"),
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationEpisodeReady,
		Episode: catalog.Episode{FeedID: 1, GUID: "ready", Title: "Ready"},
		Action:  applicationdevice.PreparationOnDevice,
	})
	report.Finish(partialCompletion(errors.New("one episode unavailable")))

	if got := output.String(); !strings.Contains(got, "Episode preparation stopped") {
		t.Fatalf("partial episode failure was not reported as stopped:\n%s", got)
	} else if strings.Contains(got, "Episode preparation complete") {
		t.Fatalf("partial episode failure was reported as complete:\n%s", got)
	}
}

func TestPreparationAcquisitionMessagesCountOnlyCacheAndDownloads(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 1203, map[int64]string{1: "News"}, false)
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCompared,
		Total: 1203,
		Summary: applicationdevice.PreparationSummary{
			OnDevice: 1199, RepairExisting: 1, CacheCandidates: 2, DownloadsNeeded: 1,
		},
	})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 1203})
	for episode := 1; episode <= 1199; episode++ {
		report.Handle(applicationdevice.PreparationEvent{
			Stage:   applicationdevice.PreparationEpisodeReady,
			Episode: catalog.Episode{FeedID: 1, GUID: "device-" + strconv.Itoa(episode)},
			Action:  applicationdevice.PreparationOnDevice,
		})
	}
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationEpisodeReady,
		Episode: catalog.Episode{FeedID: 1, GUID: "repaired"},
		Action:  applicationdevice.PreparationRepair,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCacheRetrievalCompleted, Episode: catalog.Episode{FeedID: 1, GUID: "cached"},
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationAcquired, Episode: catalog.Episode{FeedID: 1, Title: "Cached episode"},
		Action: applicationdevice.PreparationCache, Source: deviceport.MediaSourceCache,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationDownloadCompleted, Episode: catalog.Episode{FeedID: 1, GUID: "fresh"}, Action: applicationdevice.PreparationDownload,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationEpisodeReady, Episode: catalog.Episode{FeedID: 1, GUID: "cached"},
		Action: applicationdevice.PreparationCache,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCacheRetrievalCompleted, Episode: catalog.Episode{FeedID: 1, GUID: "fallback"}, Err: errors.New("cache miss"),
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationDownloadCompleted, Episode: catalog.Episode{FeedID: 1, GUID: "fallback"}, Action: applicationdevice.PreparationCache,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationAcquired, Episode: catalog.Episode{FeedID: 1, Title: "Fresh episode"},
		Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationEpisodeReady, Episode: catalog.Episode{FeedID: 1, GUID: "fresh"},
		Action: applicationdevice.PreparationDownload,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationAcquired, Episode: catalog.Episode{FeedID: 1, Title: "Fallback episode"},
		Action: applicationdevice.PreparationCache, Source: deviceport.MediaSourceNetwork,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationEpisodeReady, Episode: catalog.Episode{FeedID: 1, GUID: "fallback"},
		Action: applicationdevice.PreparationDownload,
	})
	report.Finish(nil)

	for _, want := range []string{
		"Cache 1/3: News: Cached episode",
		"Download 2/3: News: Fresh episode",
		"Download (miss) 3/3: News: Fallback episode",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("acquisition report does not include %q:\n%s", want, output.String())
		}
	}
	for _, line := range strings.Split(output.String(), "\n") {
		if (strings.Contains(line, "Cache hit:") || strings.Contains(line, "Downloaded")) && strings.Contains(line, "1203") {
			t.Fatalf("acquisition progress used all selected episodes as its denominator:\n%s", line)
		}
	}
	if !strings.Contains(output.String(), "Prepared episodes: 1203/1203") || !strings.Contains(output.String(), "Prepared from cache: 1") || !strings.Contains(output.String(), "Prepared from downloads: 2") {
		t.Fatalf("final report did not include all selected episodes:\n%s", output.String())
	}
}

func TestLateReclassificationExtendsAcquisitionDenominator(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 4, map[int64]string{1: "News"}, false)
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationCompared,
		Total:   4,
		Summary: applicationdevice.PreparationSummary{OnDevice: 3, DownloadsNeeded: 1},
	})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 4})
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationAcquired,
		Episode: catalog.Episode{FeedID: 1, Title: "Planned download"},
		Action:  applicationdevice.PreparationDownload,
		Source:  deviceport.MediaSourceNetwork,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationReclassified,
		Episode: catalog.Episode{FeedID: 1, Title: "Missing after comparison"},
		Action:  applicationdevice.PreparationDownload,
	})
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationAcquired,
		Episode: catalog.Episode{FeedID: 1, Title: "Missing after comparison"},
		Action:  applicationdevice.PreparationDownload,
		Source:  deviceport.MediaSourceNetwork,
	})

	for _, want := range []string{
		"Download 1/1: News: Planned download",
		"Download 2/2: News: Missing after comparison",
	} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("late acquisition did not extend the retrieval total:\n%s", output.String())
		}
	}
}

func TestEpisodeLabelUsesFeedAndTitleWithoutTruncation(t *testing.T) {
	if got := episodeLabel(catalog.Episode{FeedID: 1, Title: "\nNew\tEpisode  "}, map[int64]string{1: " News "}); got != "News: New Episode" {
		t.Fatalf("episode label with whitespace = %q, want single-line metadata", got)
	}
	title := strings.Repeat("界", 120)
	label := episodeLabel(catalog.Episode{FeedID: 1, Title: title}, map[int64]string{1: "News"})
	if want := "News: " + title; label != want {
		t.Fatalf("episode label = %q, want full feed/title label", label)
	}
	if got := episodeLabel(catalog.Episode{FeedID: 2, GUID: "episode-guid"}, nil); got != "episode-guid" {
		t.Fatalf("episode label fallback = %q, want GUID", got)
	}
}

func TestComparisonProgressStartsAtFirstEpisodeThenTwentyPercentMilestones(t *testing.T) {
	const total = 1202
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), total, nil, false)
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Total: total})
	for completed := 1; completed <= total; completed++ {
		report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Completed: completed, Total: total})
	}
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationCompared,
		Total:   total,
		Summary: applicationdevice.PreparationSummary{OnDevice: total},
	})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: total})
	for completed := 1; completed <= total; completed++ {
		report.Handle(applicationdevice.PreparationEvent{
			Stage:     applicationdevice.PreparationEpisodeReady,
			Episode:   catalog.Episode{FeedID: 1, GUID: strconv.Itoa(completed)},
			Action:    applicationdevice.PreparationOnDevice,
			Completed: completed,
			Total:     total,
		})
	}
	report.Finish(nil)

	for _, want := range []string{
		"Comparing episodes: 1/1202",
		"Comparing episodes: 241/1202 (20%)",
		"Comparing episodes: 481/1202 (40%)",
		"Comparing episodes: 722/1202 (60%)",
		"Comparing episodes: 962/1202 (80%)",
		"Comparing episodes: 1202/1202 (100%)",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("preparation progress does not include %q", want)
		}
	}
	if got := strings.Count(output.String(), "Comparing episodes:"); got != 6 {
		t.Errorf("comparison progress messages = %d, want 6 milestones", got)
	}
	if strings.Contains(output.String(), "0/1202") {
		t.Errorf("comparison progress started at zero:\n%s", output.String())
	}
	if strings.Contains(output.String(), "Episode preparation outcomes:") {
		t.Errorf("already-on-device episodes were included in acquisition progress:\n%s", output.String())
	}
}

func TestPreparationReportTimesComparisonAndRevalidationWithMetadataRepair(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 1, nil, true)
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Total: 1})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Completed: 1, Total: 1})
	report.Handle(applicationdevice.PreparationEvent{
		Stage: applicationdevice.PreparationCompared, Total: 1,
		Summary: applicationdevice.PreparationSummary{OnDevice: 1}, Duration: 250 * time.Millisecond,
	})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationRevalidationStarted})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationRevalidationCompleted, Duration: 750 * time.Millisecond})

	for _, want := range []string{
		"Checking MP3 tags for repair",
		"Episode comparison: 250ms",
		"Episodes on device: 1",
		"Repairs needed: 0",
		"Rechecking device media",
		"Media revalidation: 750ms",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("timed preparation report does not include %q:\n%s", want, output.String())
		}
	}
	if comparison := strings.Index(output.String(), "Episode comparison:"); comparison < 0 || strings.Index(output.String(), "Rechecking device media") < comparison {
		t.Fatalf("comparison/revalidation phases are out of order:\n%s", output.String())
	}
	if got := maximumExpandedLineWidth(output.String()); got > 80 {
		t.Fatalf("timed preparation summary is %d columns wide, max is 80:\n%s", got, output.String())
	}
}
