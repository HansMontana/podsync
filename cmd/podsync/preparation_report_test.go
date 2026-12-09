package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestPreparationReportSeparatesCacheCandidatesFromCompletedSources(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 2, true)
	deviceEpisode := catalog.Episode{FeedID: 1, GUID: "device"}
	cacheEpisode := catalog.Episode{FeedID: 1, GUID: "cache"}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Completed: 1, Total: 2, Episode: deviceEpisode})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Completed: 2, Total: 2, Episode: cacheEpisode})
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationCompared,
		Total:   2,
		Summary: applicationdevice.PreparationSummary{OnDevice: 1, CacheCandidates: 1},
	})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 2})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquired, Episode: cacheEpisode, Action: applicationdevice.PreparationCache, Source: deviceport.MediaSourceNetwork})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: deviceEpisode, Action: applicationdevice.PreparationOnDevice, Completed: 1, Total: 2})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: cacheEpisode, Action: applicationdevice.PreparationDownload, Source: deviceport.MediaSourceNetwork, Completed: 2, Total: 2})
	report.Finish(nil)

	for _, want := range []string{
		"Comparing selected episodes against existing device media and cache candidates: 2/2",
		"cache candidates 1",
		"Downloads completed: 1 (planned 0, cache fallbacks 1)",
		"Retrieved from cache: 0 of 1 candidates",
		"Episode preparation complete: on-device 1, repaired 0, cache 0, downloaded 1, skipped 0",
	} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("preparation report does not include %q:\n%s", want, output.String())
		}
	}
}

func TestPreparationReportExplainsSyncWithoutMediaRetrieval(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 1, false)
	episode := catalog.Episode{FeedID: 1, GUID: "already-on-device"}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationComparing, Completed: 1, Total: 1, Episode: episode})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationCompared, Total: 1, Summary: applicationdevice.PreparationSummary{OnDevice: 1}})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 1})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: episode, Action: applicationdevice.PreparationOnDevice, Completed: 1, Total: 1})
	report.Finish(nil)

	if !strings.Contains(output.String(), "No cache or network acquisition required") || !strings.Contains(output.String(), "on-device 1, repaired 0, cache 0, downloaded 0") {
		t.Fatalf("no-retrieval report is unclear:\n%s", output.String())
	}
}

func TestPreparationReportCountsFailedAndUnattemptedEpisodes(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 3, false)
	first := catalog.Episode{FeedID: 1, GUID: "first"}
	second := catalog.Episode{FeedID: 1, GUID: "second"}
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationCompared, Total: 3, Summary: applicationdevice.PreparationSummary{DownloadsNeeded: 3}})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 3})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationAcquired, Episode: first, Source: deviceport.MediaSourceNetwork})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeReady, Episode: first, Action: applicationdevice.PreparationDownload, Completed: 1, Total: 3})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationEpisodeFailed, Episode: second, Err: errors.New("synthetic failure")})
	report.Finish(errors.New("synthetic failure"))

	if !strings.Contains(output.String(), "prepared 1/3, skipped 0 (cache 0, network 0), failed 1, not attempted 1") {
		t.Fatalf("preparation failure report is inaccurate:\n%s", output.String())
	}
}
