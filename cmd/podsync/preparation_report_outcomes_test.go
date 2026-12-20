package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestPreparationReportKeepsIntermediateSkippedEpisodeUnresolved(t *testing.T) {
	var output bytes.Buffer
	report := newSyncPreparationReport(logging.New(&output), 1, nil, false)
	episode := catalog.Episode{FeedID: 1, GUID: "interrupted", Title: "Needs replacement"}
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationCompared,
		Total:   1,
		Summary: applicationdevice.PreparationSummary{DownloadsNeeded: 1},
	})
	report.Handle(applicationdevice.PreparationEvent{Stage: applicationdevice.PreparationStarted, Total: 1})
	report.Handle(applicationdevice.PreparationEvent{
		Stage:   applicationdevice.PreparationEpisodeSkipped,
		Episode: episode,
		Err:     errors.New("HTTP 404"),
	})
	report.RecordEpisodeSyncResult(applicationdevice.EpisodeSyncResult{
		Skipped: 1,
		Failures: []applicationdevice.EpisodeFailure{
			{Episode: episode, Err: errors.New("HTTP 404")},
		},
	}, false)
	report.Finish(context.Canceled)

	if !strings.Contains(output.String(), "Episodes unresolved: 1 episode") ||
		strings.Contains(output.String(), "Episodes unavailable:") {
		t.Fatalf("intermediate preparation report classified skipped media as unavailable:\n%s", output.String())
	}
}
