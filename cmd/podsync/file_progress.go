package main

import (
	"fmt"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
)

type fileProgressKey struct {
	phase string
	batch int
}

type syncFileProgressLogger struct {
	logger   *logging.Logger
	progress map[fileProgressKey]*progressMilestones
}

func newSyncFileProgressLogger(logger *logging.Logger) *syncFileProgressLogger {
	return &syncFileProgressLogger{logger: logger, progress: make(map[fileProgressKey]*progressMilestones)}
}

func (report *syncFileProgressLogger) Handle(event applicationdevice.FileProgress) {
	if event.Phase == "manifest" || event.Phase == "verify" {
		return
	}
	key := fileProgressKey{phase: event.Phase, batch: event.Batch}
	milestones := report.progress[key]
	if milestones == nil {
		created := newProgressMilestones(event.Total)
		milestones = &created
		report.progress[key] = milestones
	}
	percent, shouldLog := milestones.Advance(event.Completed)
	if !shouldLog {
		return
	}
	label := "Updated files"
	switch event.Phase {
	case "copy":
		label = "Copied files"
	case "playlist":
		label = "Wrote playlists"
	case "delete":
		label = "Removed managed files"
	}
	if event.Batch > 0 {
		label += fmt.Sprintf(" (batch %d)", event.Batch)
	}
	report.logger.Info(fmt.Sprintf("%s: %s", label, progressCount(event.Completed, event.Total, percent)))
}
