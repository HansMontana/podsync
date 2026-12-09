package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
)

func TestFeedRefreshProgressUsesMilestonesAndReportsEveryFailure(t *testing.T) {
	var output bytes.Buffer
	progress := newFeedRefreshProgress(logging.New(&output).WithComponent("feed"), 5, map[int64]string{2: "source-two", 4: "source-four"})
	progress.Start()
	for completed := 1; completed <= 5; completed++ {
		event := applicationcatalog.RefreshProgress{Completed: completed, Total: 5, FeedID: int64(completed)}
		if completed == 2 || completed == 4 {
			event.Err = errors.New("synthetic fetch failure")
		}
		progress.Handle(event)
	}

	for _, want := range []string{
		"Source refresh progress: 1/5 (20%)",
		"Source refresh progress: 2/5 (40%)",
		"Source refresh progress: 3/5 (60%)",
		"Source refresh progress: 4/5 (80%)",
		"Source refresh progress: 5/5 (100%)",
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
