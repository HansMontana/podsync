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
	progress := newFeedRefreshProgress(logging.New(&output).WithComponent("feed"), 5, map[int64]string{2: "source-two", 4: "source-four"}, nil)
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
		"Refresh setup: 5 feeds",
		"Loading refresh catalog",
		"Catalog load: 100ms",
		"Fetch/parse: 5 feeds",
		"Feed progress: 1/5 (20%)",
		"Feed progress: 2/5 (40%)",
		"Feed progress: 3/5 (60%)",
		"Feed progress: 4/5 (80%)",
		"Feed progress: 5/5 (100%)",
		"Feed requests complete: 5",
		"Fetch/parse time: ",
		"Applying feed results",
		"Feed apply: 1.25s",
		"Saving catalog",
		"Catalog save: 250ms",
		"WARN\tfeed\trefresh source source-two: synthetic fetch failure",
		"WARN\tfeed\trefresh source source-four: synthetic fetch failure",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("feed refresh output does not contain %q:\n%s", want, output.String())
		}
	}
	if got := maximumExpandedLineWidth(output.String()); got > 80 {
		t.Fatalf("feed refresh log line is %d columns wide, max is 80:\n%s", got, output.String())
	}
}

func maximumExpandedLineWidth(output string) int {
	maximum := 0
	for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
		if !strings.Contains(line, "\tINFO\t") {
			continue
		}
		column := 0
		for _, character := range line {
			if character == '\t' {
				column += 8 - column%8
			} else {
				column++
			}
		}
		if column > maximum {
			maximum = column
		}
	}
	return maximum
}

func TestFeedRefreshProgressReportsSkippedCatalogSave(t *testing.T) {
	var output bytes.Buffer
	progress := newFeedRefreshProgress(logging.New(&output).WithComponent("feed"), 1, nil, nil)
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshSaveSkipped})
	if !strings.Contains(output.String(), "No catalog changes needed saving") {
		t.Fatalf("unchanged refresh save was not reported:\n%s", output.String())
	}
}

func TestFeedRefreshProgressLogsApplicationFailures(t *testing.T) {
	var output bytes.Buffer
	progress := newFeedRefreshProgress(logging.New(&output).WithComponent("feed"), 1, map[int64]string{1: "news"}, nil)
	progress.Handle(applicationcatalog.RefreshProgress{Stage: applicationcatalog.RefreshFeedApplyFailed, FeedID: 1, Err: errors.New("candidate rejected")})
	if !strings.Contains(output.String(), "apply refreshed source news: candidate rejected") {
		t.Fatalf("application failure was not logged:\n%s", output.String())
	}
}
