package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
)

func TestSyncFileProgressShowsBatchLocalCountsAndMilestones(t *testing.T) {
	var output bytes.Buffer
	report := newSyncFileProgressLogger(logging.New(&output).WithComponent("sync"))
	for _, event := range []applicationdevice.FileProgress{
		{Phase: "copy", Batch: 1, Completed: 1, Total: 200},
		{Phase: "copy", Batch: 1, Completed: 40, Total: 200},
		{Phase: "copy", Batch: 1, Completed: 80, Total: 200},
		{Phase: "copy", Batch: 1, Completed: 120, Total: 200},
		{Phase: "copy", Batch: 1, Completed: 160, Total: 200},
		{Phase: "copy", Batch: 1, Completed: 200, Total: 200},
		{Phase: "copy", Batch: 2, Completed: 1, Total: 2},
		{Phase: "copy", Batch: 2, Completed: 2, Total: 2},
		{Phase: "playlist", Batch: 3, Completed: 1, Total: 3},
		{Phase: "playlist", Completed: 1, Total: 1},
	} {
		report.Handle(event)
	}

	for _, want := range []string{
		"Copied files (batch 1): 1/200 (<1%)",
		"Copied files (batch 1): 40/200 (20%)",
		"Copied files (batch 1): 80/200 (40%)",
		"Copied files (batch 1): 120/200 (60%)",
		"Copied files (batch 1): 160/200 (80%)",
		"Copied files (batch 1): 200/200 (100%)",
		"Copied files (batch 2): 1/2 (50%)",
		"Copied files (batch 2): 2/2 (100%)",
		"Wrote playlists (batch 3): 1/3 (33%)",
		"Wrote playlists: 1/1 (100%)",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("file progress does not include %q:\n%s", want, output.String())
		}
	}
}

func TestSyncFileProgressDoesNotLogManifestPresentationEvents(t *testing.T) {
	var output bytes.Buffer
	report := newSyncFileProgressLogger(logging.New(&output).WithComponent("sync"))
	report.Handle(applicationdevice.FileProgress{Phase: "manifest", Started: true, Total: 1, Relative: "Podsync/managed-files.txt"})
	report.Handle(applicationdevice.FileProgress{Phase: "manifest", Completed: 1, Total: 1, Relative: "Podsync/managed-files.txt"})
	if output.Len() != 0 {
		t.Fatalf("manifest presentation events changed the append-only diagnostic log: %s", output.String())
	}
}
