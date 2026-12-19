package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
)

func TestUpdateProgressAccountsForApplyFailuresUntilAuthoritativeReport(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFetchStarted, Total: 2}, map[int64]string{1: "first", 2: "second"})
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 1, Completed: 1, Total: 2}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 2, Completed: 2, Total: 2}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyStarted}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedApplyFailed, FeedID: 1, Err: errors.New("candidate rejected")}, nil)
	snapshot := progress.Snapshot()
	if snapshot.FeedFailures != 1 || snapshot.FeedsSucceeded != 0 || !snapshot.FeedApplyStarted || snapshot.FeedApplyComplete {
		t.Fatalf("live apply failure state = %+v", snapshot)
	}
	if len(snapshot.WarningExamples) != 1 || !strings.Contains(snapshot.WarningExamples[0], "first") {
		t.Fatalf("apply failure warning = %+v", snapshot.WarningExamples)
	}
	progress.SetRefreshReport(applicationcatalog.RefreshReport{Refreshed: 1, Failures: []applicationcatalog.RefreshFailure{{FeedID: 1, Err: errors.New("candidate rejected")}}})
	snapshot = progress.Snapshot()
	if snapshot.FeedFailures != 1 || snapshot.FeedsSucceeded != 1 {
		t.Fatalf("authoritative report double-counted apply failure: %+v", snapshot)
	}
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyCompleted}, nil)
	if snapshot = progress.Snapshot(); !snapshot.FeedApplyComplete {
		t.Fatalf("apply completion was not reflected: %+v", snapshot)
	}
}
