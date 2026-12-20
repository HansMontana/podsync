package main

import (
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
)

func TestCopyRowsShowFilenameAndRetainFullRelativeIdentity(t *testing.T) {
	const relative = "Podcasts/news/episode.mp3"
	for _, test := range []struct {
		name     string
		progress *updateProgress
	}{
		{name: "update", progress: newUpdateProgress(time.Now(), "")},
		{name: "sync", progress: newSyncProgress(time.Now(), "")},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.progress.HandleFile(applicationdevice.FileProgress{
				Phase: "copy", Started: true, Total: 1, Relative: relative, TotalBytes: 8192,
			})
			test.progress.HandleFile(applicationdevice.FileProgress{
				Phase: "copy", Total: 1, Relative: relative, Bytes: 4096, TotalBytes: 8192,
			})
			snapshot := test.progress.Snapshot()
			snapshot.CurrentFileBytesPerSecond = 1024
			snapshot.CurrentFileRateSampleAt = time.Now()
			snapshot.CurrentFileStartedAt = time.Now().Add(-65 * time.Second)

			if snapshot.CurrentCopy != relative {
				t.Fatalf("internal copy destination = %q, want full relative path %q", snapshot.CurrentCopy, relative)
			}
			var copyRow *updateProgressRow
			for _, row := range updateProgressRows(snapshot) {
				if row.phase == "Copy" {
					copyRow = &row
					break
				}
			}
			if copyRow == nil {
				t.Fatal("active Copy row is missing")
			}
			if copyRow.key != "copy-file:"+relative || copyRow.label != "episode.mp3" {
				t.Fatalf("Copy row identity/label = %q/%q, want full-path key and filename label", copyRow.key, copyRow.label)
			}
			if !copyRow.hasProgress || copyRow.fraction != 0.5 ||
				copyRow.count != "4/8 KiB" || copyRow.rate != "1.0 KiB/s" {
				t.Fatalf("Copy row lost transfer measurements: %+v", copyRow)
			}

			view := renderUpdateProgress(snapshot, 120, 24, ">", progress.New(), false, false)
			if !strings.Contains(view, "episode.mp3") || strings.Contains(view, relative) ||
				!strings.Contains(view, "4/8 KiB") || !strings.Contains(view, "1.0 KiB/s") {
				t.Fatalf("interactive Copy row did not use a filename-only label with transfer details:\n%s", view)
			}
		})
	}
}
