package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

const maxEpisodeLabelRunes = 100

type syncPreparationReport struct {
	logger               *logging.Logger
	total                int
	feedNames            map[int64]string
	compared             int
	planned              applicationdevice.PreparationSummary
	comparisonOK         bool
	repairMetadata       bool
	lateCacheCandidates  int
	lateDownloads        int
	acquisitionTotal     int
	acquisitionCompleted int
	terminal             map[string]struct{}
	comparisonProgress   progressMilestones
	cache                int
	download             int
	cacheFallbacks       int
	onDevice             int
	repaired             int
	cacheReady           int
	downloadReady        int
	skipped              int
	skippedCache         int
	skippedNetwork       int
	failed               int
}

func newSyncPreparationReport(logger *logging.Logger, total int, feedNames map[int64]string, repairMetadata bool) *syncPreparationReport {
	return &syncPreparationReport{
		logger: logger, total: total, feedNames: feedNames, repairMetadata: repairMetadata,
		terminal: make(map[string]struct{}, total), comparisonProgress: newProgressMilestones(total),
	}
}

func (report *syncPreparationReport) Handle(event applicationdevice.PreparationEvent) {
	switch event.Stage {
	case applicationdevice.PreparationComparing:
		report.compared = event.Completed
		if event.Completed == 0 {
			report.comparisonProgress.Start()
			if report.repairMetadata && event.Total > 0 {
				report.logger.Info("Checking existing MP3 tags for repair during comparison")
			}
		} else if percent, ok := report.comparisonProgress.Advance(event.Completed); ok {
			report.logger.Info(fmt.Sprintf("Comparing episodes: %s", progressCount(event.Completed, event.Total, percent)))
		}
	case applicationdevice.PreparationCompared:
		report.planned = event.Summary
		report.comparisonOK = true
		report.acquisitionTotal = event.Summary.CacheCandidates + event.Summary.DownloadsNeeded
		report.logger.Info(fmt.Sprintf("Episode comparison complete in %s (planned): on-device %d, repair existing %d, cache candidates %d, require download %d", event.Duration.Round(time.Millisecond), event.Summary.OnDevice, event.Summary.RepairExisting, event.Summary.CacheCandidates, event.Summary.DownloadsNeeded))
	case applicationdevice.PreparationReclassified:
		switch event.Action {
		case applicationdevice.PreparationCache:
			report.lateCacheCandidates++
			report.acquisitionTotal++
		case applicationdevice.PreparationDownload:
			report.lateDownloads++
			report.acquisitionTotal++
		}
	case applicationdevice.PreparationStarted:
		report.logger.Info("Preparing episode media")
	case applicationdevice.PreparationRevalidationStarted:
		report.logger.Info("Revalidating existing device media")
	case applicationdevice.PreparationRevalidationCompleted:
		report.logger.Info(fmt.Sprintf("Existing device media revalidated in %s", event.Duration.Round(time.Millisecond)))
	case applicationdevice.PreparationAcquired:
		if event.Source == "" {
			return
		}
		report.acquisitionCompleted++
		if report.acquisitionTotal < report.acquisitionCompleted {
			report.acquisitionTotal = report.acquisitionCompleted
		}
		label := episodeLabel(event.Episode, report.feedNames)
		switch event.Source {
		case deviceport.MediaSourceCache:
			report.cache++
			report.logger.Info(fmt.Sprintf("Cache hit: %d/%d — %s", report.acquisitionCompleted, report.acquisitionTotal, label))
		case deviceport.MediaSourceNetwork:
			report.download++
			outcome := "Downloaded"
			if event.Action == applicationdevice.PreparationCache {
				report.cacheFallbacks++
				outcome += " (cache miss)"
			}
			report.logger.Info(fmt.Sprintf("%s: %d/%d — %s", outcome, report.acquisitionCompleted, report.acquisitionTotal, label))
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
	case applicationdevice.PreparationEpisodeSkipped:
		if report.markTerminal(event) {
			report.skipped++
			switch event.Source {
			case deviceport.MediaSourceCache:
				report.skippedCache++
			case deviceport.MediaSourceNetwork:
				report.skippedNetwork++
			}
		}
	case applicationdevice.PreparationEpisodeFailed:
		if report.markTerminal(event) {
			report.failed++
		}
	}
}

func episodeLabel(episode catalog.Episode, feedNames map[int64]string) string {
	title := strings.Join(strings.Fields(episode.Title), " ")
	if title == "" {
		title = strings.Join(strings.Fields(episode.GUID), " ")
	}
	if title == "" {
		title = strings.Join(strings.Fields(episode.Enclosure.URL), " ")
	}
	if title == "" {
		title = "Unknown episode"
	}
	if feedName := strings.Join(strings.Fields(feedNames[episode.FeedID]), " "); feedName != "" {
		title = feedName + ": " + title
	}
	runes := []rune(title)
	if len(runes) > maxEpisodeLabelRunes {
		return string(runes[:maxEpisodeLabelRunes-3]) + "..."
	}
	return title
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
