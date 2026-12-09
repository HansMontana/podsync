package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
)

func TestFeedRefreshProgressUsesMilestonesAndReportsEveryFailure(t *testing.T) {
	var output bytes.Buffer
	progress := newFeedRefreshProgress(logging.New(&output).WithComponent("feed"), 5, map[int64]string{2: "source-two", 4: "source-four"})
	progress.Start()
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshStateLoadStarted})
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshStateLoadCompleted, Elapsed: 100 * time.Millisecond})
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFetchStarted, Total: 5})
	for completed := 1; completed <= 5; completed++ {
		event := applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedCompleted, Completed: completed, Total: 5, FeedID: int64(completed)}
		if completed == 2 || completed == 4 {
			event.Err = errors.New("synthetic fetch failure")
		}
		progress.Handle(event)
	}
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyStarted})
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshApplyCompleted, Elapsed: 1250 * time.Millisecond})
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshSaveStarted})
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshSaveCompleted, Elapsed: 250 * time.Millisecond})

	for _, want := range []string{
		"Preparing to refresh 5 source feeds",
		"Loading catalog state for refresh",
		"Refresh catalog state loaded in 100ms",
		"Fetching and parsing 5 source feeds",
		"Source refresh progress: 1/5 (20%)",
		"Source refresh progress: 2/5 (40%)",
		"Source refresh progress: 3/5 (60%)",
		"Source refresh progress: 4/5 (80%)",
		"Source refresh progress: 5/5 (100%)",
		"Feed refresh attempts completed: 5 in ",
		"Applying refreshed feed results",
		"Applied refreshed feed results in 1.25s",
		"Saving refreshed catalog",
		"Saved refreshed catalog in 250ms",
		"WARN\tfeed\trefresh source source-two: synthetic fetch failure",
		"WARN\tfeed\trefresh source source-four: synthetic fetch failure",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("feed refresh output does not contain %q:\n%s", want, output.String())
		}
	}
	if strings.Contains(output.String(), "0/5") {
		t.Fatalf("feed refresh progress started at zero:\n%s", output.String())
	}
}

func TestFeedRefreshProgressReportsSkippedCatalogSave(t *testing.T) {
	var output bytes.Buffer
	progress := newFeedRefreshProgress(logging.New(&output).WithComponent("feed"), 1, nil)
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshSaveSkipped})
	if !strings.Contains(output.String(), "Refreshed catalog unchanged; save skipped") {
		t.Fatalf("unchanged refresh save was not reported:\n%s", output.String())
	}
}
