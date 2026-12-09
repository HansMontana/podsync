package main

import (
	"fmt"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/application/deviceport"
)

type syncPreparationReport struct {
	logger              *logging.Logger
	total               int
	cacheEnabled        bool
	compared            int
	planned             applicationdevice.PreparationSummary
	comparisonOK        bool
	lateCacheCandidates int
	lateDownloads       int
	terminal            map[string]struct{}
	comparisonProgress  progressMilestones
	outcomeProgress     progressMilestones
	cache               int
	download            int
	cacheFallbacks      int
	onDevice            int
	repaired            int
	cacheReady          int
	downloadReady       int
	skipped             int
	skippedCache        int
	skippedNetwork      int
	failed              int
}

func newSyncPreparationReport(logger *logging.Logger, total int, cacheEnabled bool) *syncPreparationReport {
	return &syncPreparationReport{
		logger: logger, total: total, cacheEnabled: cacheEnabled,
		terminal:           make(map[string]struct{}, total),
		comparisonProgress: newProgressMilestones(total), outcomeProgress: newProgressMilestones(total),
	}
}

func (report *syncPreparationReport) Handle(event applicationdevice.PreparationEvent) {
	switch event.Stage {
	case applicationdevice.PreparationComparing:
		report.compared = event.Completed
		if event.Completed == 0 {
			if percent, ok := report.comparisonProgress.Start(); ok {
				report.logger.Info(fmt.Sprintf("Comparing selected episodes against existing device media%s: %d/%d (%d%%)", cacheComparisonLabel(report.cacheEnabled), event.Completed, event.Total, percent))
			}
		} else if percent, ok := report.comparisonProgress.Advance(event.Completed); ok {
			comparison := "Comparing selected episodes against existing device media"
			if report.cacheEnabled {
				comparison += " and cache candidates"
			}
			report.logger.Info(fmt.Sprintf("%s: %d/%d (%d%%)", comparison, event.Completed, event.Total, percent))
		}
	case applicationdevice.PreparationCompared:
		report.planned = event.Summary
		report.comparisonOK = true
		report.logger.Info(fmt.Sprintf("Episode comparison complete (planned): on-device %d, repair existing %d, cache candidates %d, require download %d", event.Summary.OnDevice, event.Summary.RepairExisting, event.Summary.CacheCandidates, event.Summary.DownloadsNeeded))
	case applicationdevice.PreparationReclassified:
		switch event.Action {
		case applicationdevice.PreparationCache:
			report.lateCacheCandidates++
		case applicationdevice.PreparationDownload:
			report.lateDownloads++
		}
	case applicationdevice.PreparationStarted:
		report.logger.Info("Preparing episode media")
		if percent, ok := report.outcomeProgress.Start(); ok {
			report.logOutcomeProgress(len(report.terminal), percent)
		}
	case applicationdevice.PreparationAcquired:
		switch event.Source {
		case deviceport.MediaSourceCache:
			report.cache++
			if report.cache == 1 {
				report.logger.Info("Retrieved first episode from cache")
			}
		case deviceport.MediaSourceNetwork:
			report.download++
			if event.Action == applicationdevice.PreparationCache {
				report.cacheFallbacks++
			}
			if report.download == 1 {
				report.logger.Info("Downloaded first episode from source")
			}
		}
	case applicationdevice.PreparationEpisodeReady:
		if !report.markTerminal(event) {
			return
		}
		switch event.Action {
		case applicationdevice.PreparationOnDevice:
			report.onDevice++
		case applicationdevice.PreparationRepair:
			report.repaired++
		case applicationdevice.PreparationCache:
			report.cacheReady++
		case applicationdevice.PreparationDownload:
			report.downloadReady++
		}
		report.advanceOutcomeProgress()
	case applicationdevice.PreparationEpisodeSkipped:
		if report.markTerminal(event) {
			report.skipped++
			switch event.Source {
			case deviceport.MediaSourceCache:
				report.skippedCache++
			case deviceport.MediaSourceNetwork:
				report.skippedNetwork++
			}
			report.advanceOutcomeProgress()
		}
	case applicationdevice.PreparationEpisodeFailed:
		if report.markTerminal(event) {
			report.failed++
			report.advanceOutcomeProgress()
		}
	}
}

func cacheComparisonLabel(enabled bool) string {
	if enabled {
		return " and cache candidates"
	}
	return ""
}

func (report *syncPreparationReport) advanceOutcomeProgress() {
	if percent, ok := report.outcomeProgress.Advance(len(report.terminal)); ok {
		report.logOutcomeProgress(len(report.terminal), percent)
	}
}

func (report *syncPreparationReport) logOutcomeProgress(completed, percent int) {
	report.logger.Info(fmt.Sprintf("Episode preparation outcomes: %d/%d (%d%%)", completed, report.total, percent))
}

func (report *syncPreparationReport) markTerminal(event applicationdevice.PreparationEvent) bool {
	key := event.Episode.IdentityKey()
	if _, exists := report.terminal[key]; exists {
		return false
	}
	report.terminal[key] = struct{}{}
	return true
}

func (report *syncPreparationReport) Finish(err error) {
	if !report.comparisonOK {
		if err != nil {
			report.logger.Warn(fmt.Sprintf("Episode comparison stopped: %d/%d episodes compared", report.compared, report.total))
		}
		return
	}
	notAttempted := report.total - len(report.terminal)
	if err != nil && (report.failed > 0 || notAttempted > 0) {
		report.logger.Warn(fmt.Sprintf("Episode preparation stopped: cache %d, downloaded %d, prepared %d/%d, skipped %d (cache %d, network %d), failed %d, not attempted %d", report.cache, report.download, report.onDevice+report.repaired+report.cacheReady+report.downloadReady, report.total, report.skipped, report.skippedCache, report.skippedNetwork, report.failed, notAttempted))
		return
	}
	candidateTotal := report.planned.CacheCandidates + report.lateCacheCandidates
	plannedDownloads := report.planned.DownloadsNeeded + report.lateDownloads
	if candidateTotal > 0 || report.cache > 0 {
		report.logger.Info(fmt.Sprintf("Retrieved from cache: %d of %d candidates", report.cache, candidateTotal))
	}
	if plannedDownloads > 0 || report.download > 0 {
		report.logger.Info(fmt.Sprintf("Downloads completed: %d (planned %d, cache fallbacks %d)", report.download, plannedDownloads, report.cacheFallbacks))
	}
	if candidateTotal == 0 && plannedDownloads == 0 && report.cache == 0 && report.download == 0 {
		report.logger.Info("No cache or network acquisition required")
	}
	message := fmt.Sprintf("Episode preparation complete: on-device %d, repaired %d, cache %d, downloaded %d, skipped %d (cache %d, network %d)", report.onDevice, report.repaired, report.cacheReady, report.downloadReady, report.skipped, report.skippedCache, report.skippedNetwork)
	if err != nil {
		report.logger.Info(message + "; subsequent sync work failed")
		return
	}
	report.logger.Info(message)
}
