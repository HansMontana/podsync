package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
)

func TestUpdateProgressAccountsForApplyFailuresUntilAuthoritativeReport(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFetchStarted, Total: 1}, map[int64]string{1: "first"})
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 1, FeedName: "First", Total: 1}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 1, Completed: 1, Total: 1}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyStarted}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedApplyFailed, FeedID: 1, Err: errors.New("candidate rejected")}, nil)
	snapshot := progress.Snapshot()
	if snapshot.FeedFailures != 1 || snapshot.FeedRequestFailures != 0 || snapshot.FeedsSucceeded != 0 || !snapshot.FeedApplyStarted || snapshot.FeedApplyComplete {
		t.Fatalf("live apply failure state = %+v", snapshot)
	}
	if len(snapshot.WarningExamples) != 1 || !strings.Contains(snapshot.WarningExamples[0], "first") {
		t.Fatalf("apply failure warning = %+v", snapshot.WarningExamples)
	}
	if got := fetchPhaseState(snapshot); got != updateRowComplete {
		t.Fatalf("fetch-phase outcome after application failure = %v, want complete", got)
	}
	if got := renderedFetchRow(snapshot); !strings.Contains(got, "✓") {
		t.Fatalf("rendered fetch phase after application failure = %q, want successful row", got)
	}
	progress.SetRefreshReport(applicationcatalog.RefreshReport{Refreshed: 1, Failures: []applicationcatalog.RefreshFailure{{FeedID: 1, Err: errors.New("candidate rejected")}}})
	snapshot = progress.Snapshot()
	if snapshot.FeedFailures != 1 || snapshot.FeedsSucceeded != 1 {
		t.Fatalf("authoritative report double-counted apply failure: %+v", snapshot)
	}
	if got := fetchPhaseState(snapshot); got != updateRowPending {
		t.Fatalf("fetch-phase row after authoritative report = %v, want hidden", got)
	}
	if summary := renderFinalUpdateSummary(snapshot, false); !strings.Contains(summary, "1 refreshed | 1 failed") {
		t.Fatalf("final summary did not reconcile authoritative report:\n%s", summary)
	}
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyCompleted}, nil)
	if snapshot = progress.Snapshot(); !snapshot.FeedApplyComplete {
		t.Fatalf("apply completion was not reflected: %+v", snapshot)
	}
}

func TestUpdateProgressMarksActualFetchFailureOnFetchRow(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFetchStarted, Total: 1}, map[int64]string{1: "first"})
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 1, FeedName: "First", Total: 1}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 1, Completed: 1, Total: 1, Err: errors.New("network unavailable")}, nil)
	snapshot := progress.Snapshot()
	if snapshot.FeedFailures != 1 || snapshot.FeedRequestFailures != 1 || fetchPhaseState(snapshot) != updateRowWarning {
		t.Fatalf("fetch failure state = row %v, aggregate failures %d; want warning and one failure", fetchPhaseState(snapshot), snapshot.FeedFailures)
	}
	if got := renderedFetchRow(snapshot); !strings.Contains(got, "⚠") {
		t.Fatalf("rendered actual fetch failure = %q, want warning row", got)
	}
}

func fetchPhaseState(snapshot updateProgressSnapshot) updateRowState {
	for _, row := range updateProgressRows(snapshot) {
		if row.key == "feed-fetch" {
			return row.state
		}
	}
	return updateRowPending
}

func renderedFetchRow(snapshot updateProgressSnapshot) string {
	view := renderUpdateProgress(snapshot, 120, 24, "*", progress.New(), false, true)
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "source requests") {
			return line
		}
	}
	return ""
}
