package main

import (
	"bytes"
	"errors"
	"strconv"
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

func TestPreparationProgressLogsTwentyPercentMilestones(t *testing.T) {
	const total = 1202
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), total, false)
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
		"Comparing selected episodes against existing device media: 0/1202 (0%)",
		"Comparing selected episodes against existing device media: 241/1202 (20%)",
		"Comparing selected episodes against existing device media: 481/1202 (40%)",
		"Comparing selected episodes against existing device media: 722/1202 (60%)",
		"Comparing selected episodes against existing device media: 962/1202 (80%)",
		"Comparing selected episodes against existing device media: 1202/1202 (100%)",
		"Episode preparation outcomes: 0/1202 (0%)",
		"Episode preparation outcomes: 241/1202 (20%)",
		"Episode preparation outcomes: 481/1202 (40%)",
		"Episode preparation outcomes: 722/1202 (60%)",
		"Episode preparation outcomes: 962/1202 (80%)",
		"Episode preparation outcomes: 1202/1202 (100%)",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("preparation progress does not include %q", want)
		}
	}
	if got := strings.Count(output.String(), "Comparing selected episodes against existing device media:"); got != 6 {
		t.Errorf("comparison progress messages = %d, want 6 milestones", got)
	}
	if got := strings.Count(output.String(), "Episode preparation outcomes:"); got != 6 {
		t.Errorf("preparation outcome messages = %d, want 6 milestones", got)
	}
}
