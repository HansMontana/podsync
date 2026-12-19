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
	observe    applicationcatalog.RefreshProgressFunc
}

func newFeedRefreshProgress(logger *logging.Logger, total int, sourceIDs map[int64]string, observe applicationcatalog.RefreshProgressFunc) *feedRefreshProgress {
	return &feedRefreshProgress{
		logger: logger, total: total, sourceIDs: sourceIDs,
		milestones: newProgressMilestones(total), observe: observe,
	}
}

func (progress *feedRefreshProgress) Start() {
	if progress.total == 0 {
		progress.logger.Info("No feeds to refresh")
		return
	}
	progress.logger.Info(fmt.Sprintf("Refresh setup: %d feeds", progress.total))
}

func (progress *feedRefreshProgress) Handle(event applicationcatalog.RefreshProgress) {
	if progress.observe != nil {
		progress.observe(event)
	}
	switch event.Stage {
	case applicationcatalog.RefreshStateLoadStarted:
		progress.logger.Info("Loading refresh catalog")
	case applicationcatalog.RefreshStateLoadCompleted:
		progress.logger.Info(fmt.Sprintf("Catalog load: %s", event.Elapsed.Round(time.Millisecond)))
	case applicationcatalog.RefreshFetchStarted:
		progress.started = time.Now()
		progress.milestones.Start()
		progress.logger.Info(fmt.Sprintf("Fetch/parse: %d feeds", event.Total))
	case applicationcatalog.RefreshFeedCompleted:
		if event.Err != nil {
			sourceID, exists := progress.sourceIDs[event.FeedID]
			if !exists {
				sourceID = fmt.Sprintf("feed %d", event.FeedID)
			}
			progress.logger.Warn(fmt.Sprintf("refresh source %s: %v", sourceID, event.Err))
		}
		if percent, ok := progress.milestones.Advance(event.Completed); ok {
			progress.logger.Info(fmt.Sprintf("Feed progress: %s", progressCount(event.Completed, event.Total, percent)))
		}
		if event.Completed == event.Total && !progress.started.IsZero() {
			progress.logger.Info(fmt.Sprintf("Feed requests complete: %d", event.Total))
			progress.logger.Info(fmt.Sprintf("Fetch/parse time: %s", time.Since(progress.started).Round(time.Millisecond)))
		}
	case applicationcatalog.RefreshFeedApplyFailed:
		sourceID, exists := progress.sourceIDs[event.FeedID]
		if !exists {
			sourceID = fmt.Sprintf("feed %d", event.FeedID)
		}
		progress.logger.Warn(fmt.Sprintf("apply refreshed source %s: %v", sourceID, event.Err))
	case applicationcatalog.RefreshApplyStarted:
		progress.logger.Info("Applying feed results")
	case applicationcatalog.RefreshApplyCompleted:
		progress.logger.Info(fmt.Sprintf("Feed apply: %s", event.Elapsed.Round(time.Millisecond)))
	case applicationcatalog.RefreshSaveStarted:
		progress.logger.Info("Saving catalog")
	case applicationcatalog.RefreshSaveCompleted:
		progress.logger.Info(fmt.Sprintf("Catalog save: %s", event.Elapsed.Round(time.Millisecond)))
	case applicationcatalog.RefreshSaveSkipped:
		progress.logger.Info("No catalog changes needed saving")
	}
}
