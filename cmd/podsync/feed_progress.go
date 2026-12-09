package main

import (
	"fmt"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
)

type feedRefreshProgress struct {
	logger     *logging.Logger
	total      int
	sourceIDs  map[int64]string
	milestones progressMilestones
}

func newFeedRefreshProgress(logger *logging.Logger, total int, sourceIDs map[int64]string) *feedRefreshProgress {
	return &feedRefreshProgress{
		logger: logger, total: total, sourceIDs: sourceIDs,
		milestones: newProgressMilestones(total),
	}
}

func (progress *feedRefreshProgress) Start() {
	if progress.total == 0 {
		progress.logger.Info("Refreshing 0 source feeds")
		return
	}
	if percent, ok := progress.milestones.Start(); ok {
		progress.logger.Info(fmt.Sprintf("Refreshing source feeds: 0/%d (%d%%)", progress.total, percent))
	}
}

func (progress *feedRefreshProgress) Handle(event applicationcatalog.RefreshProgress) {
	if event.Err != nil {
		sourceID, exists := progress.sourceIDs[event.FeedID]
		if !exists {
			sourceID = fmt.Sprintf("feed %d", event.FeedID)
		}
		progress.logger.Warn(fmt.Sprintf("refresh source %s: %v", sourceID, event.Err))
	}
	if percent, ok := progress.milestones.Advance(event.Completed); ok {
		progress.logger.Info(fmt.Sprintf("Source refresh progress: %d/%d (%d%%)", event.Completed, event.Total, percent))
	}
}
