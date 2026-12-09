package main

import (
	"fmt"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
)

type feedRefreshProgress struct {
	logger     *logging.Logger
	total      int
	sourceIDs  map[int64]string
	milestones progressMilestones
	started    time.Time
}

func newFeedRefreshProgress(logger *logging.Logger, total int, sourceIDs map[int64]string) *feedRefreshProgress {
	return &feedRefreshProgress{
		logger: logger, total: total, sourceIDs: sourceIDs,
		milestones: newProgressMilestones(total),
	}
}

func (progress *feedRefreshProgress) Start() {
	if progress.total == 0 {
		progress.logger.Info("No source feeds to refresh")
		return
	}
	progress.logger.Info(fmt.Sprintf("Preparing to refresh %d source feeds", progress.total))
}

func (progress *feedRefreshProgress) Handle(event applicationcatalog.RefreshProgress) {
	switch event.Stage {
	case applicationcatalog.RefreshStateLoadStarted:
		progress.logger.Info("Loading catalog state for refresh")
	case applicationcatalog.RefreshStateLoadCompleted:
		progress.logger.Info(fmt.Sprintf("Refresh catalog state loaded in %s", event.Elapsed.Round(time.Millisecond)))
	case applicationcatalog.RefreshFetchStarted:
		progress.started = time.Now()
		progress.milestones.Start()
		progress.logger.Info(fmt.Sprintf("Fetching and parsing %d source feeds", event.Total))
	case applicationcatalog.RefreshFeedCompleted:
		if event.Err != nil {
			sourceID, exists := progress.sourceIDs[event.FeedID]
			if !exists {
				sourceID = fmt.Sprintf("feed %d", event.FeedID)
			}
			progress.logger.Warn(fmt.Sprintf("refresh source %s: %v", sourceID, event.Err))
		}
		if percent, ok := progress.milestones.Advance(event.Completed); ok {
			progress.logger.Info(fmt.Sprintf("Source refresh progress: %s", progressCount(event.Completed, event.Total, percent)))
		}
		if event.Completed == event.Total && !progress.started.IsZero() {
			progress.logger.Info(fmt.Sprintf("Feed refresh attempts completed: %d in %s", event.Total, time.Since(progress.started).Round(time.Millisecond)))
		}
	case applicationcatalog.RefreshApplyStarted:
		progress.logger.Info("Applying refreshed feed results")
	case applicationcatalog.RefreshApplyCompleted:
		progress.logger.Info(fmt.Sprintf("Applied refreshed feed results in %s", event.Elapsed.Round(time.Millisecond)))
	case applicationcatalog.RefreshSaveStarted:
		progress.logger.Info("Saving refreshed catalog")
	case applicationcatalog.RefreshSaveCompleted:
		progress.logger.Info(fmt.Sprintf("Saved refreshed catalog in %s", event.Elapsed.Round(time.Millisecond)))
	case applicationcatalog.RefreshSaveSkipped:
		progress.logger.Info("Refreshed catalog unchanged; save skipped")
	}
}
