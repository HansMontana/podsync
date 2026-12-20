package main

import (
	"context"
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

func TestRefreshProgressReconcilesRequestAndApplicationFailuresWithReport(t *testing.T) {
	progress := newRefreshProgress(time.Now(), "")
	sourceIDs := map[int64]string{1: "request-source", 2: "apply-source"}
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFetchStarted, Total: 2}, sourceIDs)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 1, FeedName: "Request source", Total: 2}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 1, Completed: 1, Total: 2, Err: errors.New("network unavailable")}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 2, FeedName: "Apply source", Total: 2}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 2, Completed: 2, Total: 2}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyStarted}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedApplyFailed, FeedID: 2, Err: errors.New("candidate rejected")}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyCompleted}, nil)
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshSaveSkipped}, nil)

	snapshot := progress.Snapshot()
	if snapshot.FeedFailures != 2 || snapshot.FeedRequestFailures != 1 || snapshot.FeedApplyFailures != 1 {
		t.Fatalf("observed refresh failures = aggregate %d, request %d, application %d; want 2/1/1", snapshot.FeedFailures, snapshot.FeedRequestFailures, snapshot.FeedApplyFailures)
	}
	if got := fetchPhaseState(snapshot); got != updateRowWarning {
		t.Fatalf("fetch row after one request failure and one application failure = %v, want request warning", got)
	}

	progress.SetRefreshReport(applicationcatalog.RefreshReport{
		Failures: []applicationcatalog.RefreshFailure{
			{FeedID: 1, Err: errors.New("network unavailable")},
			{FeedID: 2, Err: errors.New("candidate rejected")},
		},
	})
	progress.Finish(partialCompletion(errors.New("refresh incomplete")))
	snapshot = progress.Snapshot()
	if snapshot.FeedFailures != 2 || snapshot.FeedsSucceeded != 0 || !snapshot.RefreshReportReady {
		t.Fatalf("authoritative refresh report was not reconciled: %+v", snapshot)
	}
	summary := renderFinalUpdateSummary(snapshot, false)
	for _, want := range []string{"Refresh completed with warnings", "0 refreshed | 2 failed", "Catalog save", "skipped"} {
		if !strings.Contains(summary, want) {
			t.Errorf("refresh summary omits %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "Feed requests") || strings.Contains(summary, "unchanged") {
		t.Fatalf("final refresh summary retained provisional or misleading state:\n%s", summary)
	}
}

func TestRefreshProgressDoesNotInventReportOnFatalErrorOrCancellation(t *testing.T) {
	tests := []struct {
		name         string
		err          error
		wantProgress string
	}{
		{name: "fatal save", err: errors.New("save refreshed feeds: storage unavailable"), wantProgress: "2/2 completed"},
		{name: "cancellation", err: context.Canceled, wantProgress: "1/2 completed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			progress := newRefreshProgress(time.Now(), "")
			progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFetchStarted, Total: 2}, map[int64]string{1: "first", 2: "second"})
			progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 1, FeedName: "First", Total: 2}, nil)
			progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 1, Completed: 1, Total: 2, Err: errors.New("request failed")}, nil)
			if test.name == "fatal save" {
				progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 2, FeedName: "Second", Total: 2}, nil)
				progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 2, Completed: 2, Total: 2}, nil)
				progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyStarted}, nil)
				progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyCompleted}, nil)
				progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshSaveStarted}, nil)
			}
			progress.Finish(test.err)
			snapshot := progress.Snapshot()
			if snapshot.RefreshReportReady {
				t.Fatal("fatal refresh fabricated an authoritative report")
			}
			summary := renderFinalUpdateSummary(snapshot, false)
			if strings.Contains(summary, "  Feeds") || strings.Contains(summary, " refreshed | ") {
				t.Fatalf("fatal refresh reported aggregate feed outcomes:\n%s", summary)
			}
			for _, want := range []string{"Feed requests", test.wantProgress, "1 request failure"} {
				if !strings.Contains(summary, want) {
					t.Errorf("fatal refresh summary omits observed progress %q:\n%s", want, summary)
				}
			}
			if test.name == "fatal save" && !strings.Contains(summary, "not confirmed") {
				t.Fatalf("failed save was presented as persisted or rolled back:\n%s", summary)
			}
		})
	}
}

func TestUpdateProgressMarksIncompleteCatalogSaveAsUnconfirmed(t *testing.T) {
	progress := newUpdateProgress(time.Now(), "")
	progress.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshSaveStarted}, nil)

	progress.Finish(errors.New("save refreshed feeds: storage unavailable"))

	snapshot := progress.Snapshot()
	if !snapshot.Finished || snapshot.CatalogSaveState != "not confirmed" {
		t.Fatalf("finished update catalog save state = %q, want not confirmed", snapshot.CatalogSaveState)
	}
	summary := renderFinalUpdateSummary(snapshot, false)
	if !strings.Contains(summary, "not confirmed") || strings.Contains(summary, "saving") {
		t.Fatalf("incomplete catalog save was not represented as unconfirmed:\n%s", summary)
	}
}

func TestRefreshProgressEmptyAndNotModifiedReportsOnlyObservedStages(t *testing.T) {
	empty := newRefreshProgress(time.Now(), "")
	empty.SetRefreshReport(applicationcatalog.RefreshReport{})
	empty.Finish(nil)
	emptySummary := renderFinalUpdateSummary(empty.Snapshot(), false)
	if !strings.Contains(emptySummary, "0 refreshed | 0 failed") || strings.Contains(emptySummary, "Catalog save") || strings.Contains(emptySummary, "Apply feed results") {
		t.Fatalf("empty refresh summary invented application or save work:\n%s", emptySummary)
	}

	notModified := newRefreshProgress(time.Now(), "")
	notModified.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFetchStarted, Total: 1}, map[int64]string{1: "news"})
	notModified.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedStarted, FeedID: 1, FeedName: "News", Total: 1}, nil)
	notModified.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, FeedID: 1, Completed: 1, Total: 1}, nil)
	notModified.HandleRefresh(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshSaveSkipped}, nil)
	notModified.SetRefreshReport(applicationcatalog.RefreshReport{Refreshed: 1})
	notModified.Finish(nil)
	snapshot := notModified.Snapshot()
	if snapshot.FeedApplyStarted || snapshot.FeedApplyComplete {
		t.Fatalf("not-modified response invented application events: %+v", snapshot)
	}
	summary := renderFinalUpdateSummary(snapshot, false)
	if !strings.Contains(summary, "1 refreshed | 0 failed") || !strings.Contains(summary, "Catalog save") || !strings.Contains(summary, "skipped") || strings.Contains(summary, "Apply feed results") {
		t.Fatalf("not-modified refresh summary does not match observed events:\n%s", summary)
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
