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

type syncPreparationReport struct {
	logger               *logging.Logger
	total                int
	feedNames            map[int64]string
	compared             int
	planned              applicationdevice.PreparationSummary
	comparisonOK         bool
	repairMetadata       bool
	episodeResultsReady  bool
	episodesPreserved    int
	episodesUnavailable  int
	lateCacheCandidates  int
	lateDownloads        int
	acquisitionTotal     int
	acquisitionCompleted int
	terminal             map[string]struct{}
	waiting              map[string]struct{}
	waitingProcessing    map[processingReportKey]struct{}
	activeAcquisitions   map[string]struct{}
	activeDownloads      map[string]struct{}
	activeCache          map[string]struct{}
	activeProcessing     map[processingReportKey]struct{}
	processingAttempted  map[string]struct{}
	processingFailed     map[string]struct{}
	processedEpisodes    map[string]struct{}
	operationsCompleted  int
	operationsFailed     int
	comparisonProgress   progressMilestones
	cache                int
	download             int
	sharedMediaReuse     int
	cacheFallbacks       int
	onDevice             int
	repaired             int
	cacheReady           int
	downloadReady        int
	skipped              int
	skippedCache         int
	skippedNetwork       int
	skippedFailures      int
	failed               int
}

type processingReportKey struct {
	episode   string
	operation applicationdevice.ProcessingOperation
}

func newSyncPreparationReport(logger *logging.Logger, total int, feedNames map[int64]string, repairMetadata bool) *syncPreparationReport {
	return &syncPreparationReport{
		logger: logger, total: total, feedNames: feedNames, repairMetadata: repairMetadata,
		terminal: make(map[string]struct{}, total), waiting: make(map[string]struct{}, total), waitingProcessing: make(map[processingReportKey]struct{}, total),
		activeAcquisitions: make(map[string]struct{}, total), activeDownloads: make(map[string]struct{}, total),
		activeCache: make(map[string]struct{}, total), activeProcessing: make(map[processingReportKey]struct{}, total),
		processingAttempted: make(map[string]struct{}, total), processingFailed: make(map[string]struct{}, total),
		processedEpisodes:  make(map[string]struct{}, total),
		comparisonProgress: newProgressMilestones(total),
	}
}

func (report *syncPreparationReport) Handle(event applicationdevice.PreparationEvent) {
	switch event.Stage {
	case applicationdevice.PreparationComparing:
		report.compared = event.Completed
		if event.Completed == 0 {
			report.comparisonProgress.Start()
			if report.repairMetadata && event.Total > 0 {
				report.logger.Info("Checking MP3 tags for repair")
			}
		} else if percent, ok := report.comparisonProgress.Advance(event.Completed); ok {
			report.logger.Info(fmt.Sprintf("Comparing episodes: %s", progressCount(event.Completed, event.Total, percent)))
		}
	case applicationdevice.PreparationCompared:
		report.planned = event.Summary
		report.comparisonOK = true
		report.acquisitionTotal = event.Summary.CacheCandidates + event.Summary.DownloadsNeeded
		report.logger.Info(fmt.Sprintf("Episode comparison: %s", event.Duration.Round(time.Millisecond)))
		report.logger.Info(fmt.Sprintf("Episodes on device: %d", event.Summary.OnDevice))
		report.logger.Info(fmt.Sprintf("Repairs needed: %d", event.Summary.RepairExisting))
		report.logger.Info(fmt.Sprintf("Cache candidates: %d", event.Summary.CacheCandidates))
		report.logger.Info(fmt.Sprintf("Downloads needed: %d", event.Summary.DownloadsNeeded))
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
	case applicationdevice.PreparationAcquisitionQueued:
		report.waiting[event.Episode.IdentityKey()] = struct{}{}
	case applicationdevice.PreparationAcquisitionStarted:
		key := event.Episode.IdentityKey()
		delete(report.waiting, key)
		report.activeAcquisitions[key] = struct{}{}
		if len(report.activeAcquisitions) == 4 {
			report.logger.Info(fmt.Sprintf("Acquisition concurrency: 4 active, %d waiting", len(report.waiting)))
		}
	case applicationdevice.PreparationRevalidationStarted:
		report.logger.Info("Rechecking device media")
	case applicationdevice.PreparationRevalidationCompleted:
		report.logger.Info(fmt.Sprintf("Media revalidation: %s", event.Duration.Round(time.Millisecond)))
	case applicationdevice.PreparationAcquisitionCompleted:
		delete(report.waiting, event.Episode.IdentityKey())
		delete(report.activeAcquisitions, event.Episode.IdentityKey())
	case applicationdevice.PreparationCacheRetrievalStarted:
		report.activeCache[event.Episode.IdentityKey()] = struct{}{}
	case applicationdevice.PreparationCacheRetrievalCompleted:
		delete(report.activeCache, event.Episode.IdentityKey())
		if event.Err == nil {
			report.cache++
		}
	case applicationdevice.PreparationDownloadStarted:
		report.activeDownloads[event.Episode.IdentityKey()] = struct{}{}
		if len(report.activeDownloads) == 4 {
			report.logger.Info("Download concurrency: 4 active")
		}
	case applicationdevice.PreparationDownloadCompleted:
		delete(report.activeDownloads, event.Episode.IdentityKey())
		if event.Action == applicationdevice.PreparationCache {
			report.cacheFallbacks++
		}
		if event.Err == nil {
			report.download++
		}
	case applicationdevice.PreparationAcquired:
		delete(report.waiting, event.Episode.IdentityKey())
		delete(report.activeAcquisitions, event.Episode.IdentityKey())
		if event.Source == "" {
			return
		}
		report.acquisitionCompleted++
		if report.acquisitionTotal < report.acquisitionCompleted {
			report.acquisitionTotal = report.acquisitionCompleted
		}
		label := episodeLabel(event.Episode, report.feedNames)
		if event.SharedAcquisition {
			report.sharedMediaReuse++
			report.logger.Info(fmt.Sprintf("Shared media %d/%d: %s", report.acquisitionCompleted, report.acquisitionTotal, label))
			return
		}
		switch event.Source {
		case deviceport.MediaSourceCache:
			report.logger.Info(fmt.Sprintf("Cache %d/%d: %s", report.acquisitionCompleted, report.acquisitionTotal, label))
		case deviceport.MediaSourceNetwork:
			outcome := "Download"
			if event.Action == applicationdevice.PreparationCache {
				outcome += " (miss)"
			}
			report.logger.Info(fmt.Sprintf("%s %d/%d: %s", outcome, report.acquisitionCompleted, report.acquisitionTotal, label))
		}
	case applicationdevice.PreparationProcessingQueued:
		identity := event.Episode.IdentityKey()
		key := processingReportKey{episode: identity, operation: event.Operation}
		report.processingAttempted[identity] = struct{}{}
		report.waitingProcessing[key] = struct{}{}
	case applicationdevice.PreparationProcessingStarted:
		key := processingReportKey{episode: event.Episode.IdentityKey(), operation: event.Operation}
		delete(report.waitingProcessing, key)
		report.activeProcessing[key] = struct{}{}
		report.logger.Info(fmt.Sprintf("Media processing started: %s: %s", event.Operation, episodeLabel(event.Episode, report.feedNames)))
	case applicationdevice.PreparationProcessingCompleted:
		identity := event.Episode.IdentityKey()
		key := processingReportKey{episode: identity, operation: event.Operation}
		delete(report.waitingProcessing, key)
		delete(report.activeProcessing, key)
		if event.Err != nil {
			report.operationsFailed++
			report.processingFailed[identity] = struct{}{}
		} else {
			report.operationsCompleted++
		}
	case applicationdevice.PreparationProcessingCancelled:
		key := processingReportKey{episode: event.Episode.IdentityKey(), operation: event.Operation}
		delete(report.waitingProcessing, key)
	case applicationdevice.PreparationEpisodeReady:
		if !report.markTerminal(event) {
			return
		}
		identity := event.Episode.IdentityKey()
		if _, attempted := report.processingAttempted[identity]; attempted {
			if _, failed := report.processingFailed[identity]; !failed {
				report.processedEpisodes[identity] = struct{}{}
			}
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
			if event.Err != nil {
				report.skippedFailures++
			}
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
	return title
}

func (report *syncPreparationReport) markTerminal(event applicationdevice.PreparationEvent) bool {
	key := event.Episode.IdentityKey()
	delete(report.waiting, key)
	delete(report.activeAcquisitions, key)
	delete(report.activeDownloads, key)
	delete(report.activeCache, key)
	for processingKey := range report.waitingProcessing {
		if processingKey.episode == key {
			delete(report.waitingProcessing, processingKey)
		}
	}
	for processingKey := range report.activeProcessing {
		if processingKey.episode == key {
			delete(report.activeProcessing, processingKey)
		}
	}
	if _, exists := report.terminal[key]; exists {
		return false
	}
	report.terminal[key] = struct{}{}
	return true
}

func (report *syncPreparationReport) Finish(err error) {
	if !report.comparisonOK {
		if err != nil {
			report.logger.Warn("Episode comparison stopped")
			report.logger.Warn(fmt.Sprintf("Episodes compared: %d/%d", report.compared, report.total))
		}
		return
	}
	incomplete := report.total - len(report.terminal)
	if err != nil && (report.failed > 0 || report.skippedFailures > 0 || report.operationsFailed > 0 || incomplete > 0) {
		report.logger.Warn("Episode preparation stopped")
		report.logAcquisitionSummary(report.logger.Warn)
		report.logOutcomeSummary(report.logger.Warn)
		report.logProcessingSummary(report.logger.Warn)
		report.logger.Warn(fmt.Sprintf("Failed episodes: %d", report.failed))
		report.logger.Warn(fmt.Sprintf("Episodes without a final outcome: %d", incomplete))
		if len(report.waiting) > 0 {
			report.logger.Warn(fmt.Sprintf("Waiting for acquisition: %d", len(report.waiting)))
		}
		if len(report.waitingProcessing) > 0 {
			report.logger.Warn(fmt.Sprintf("Waiting for media processing: %d", len(report.waitingProcessing)))
		}
		if len(report.activeAcquisitions) > 0 || len(report.activeDownloads) > 0 || len(report.activeCache) > 0 || len(report.activeProcessing) > 0 {
			report.logger.Warn(fmt.Sprintf("Outstanding work: %d acquisitions, %d downloads, %d cache, %d processing", len(report.activeAcquisitions), len(report.activeDownloads), len(report.activeCache), len(report.activeProcessing)))
		}
		return
	}
	report.logger.Info("Episode preparation complete")
	report.logAcquisitionSummary(report.logger.Info)
	report.logOutcomeSummary(report.logger.Info)
	report.logProcessingSummary(report.logger.Info)
	if report.skippedFailures > 0 {
		report.logger.Warn(fmt.Sprintf("Episode-local failures: %d", report.skippedFailures))
	}
	if err != nil {
		report.logger.Info("A later sync phase failed")
	}
}

func (report *syncPreparationReport) logProcessingSummary(log func(string)) {
	if len(report.processingAttempted) == 0 && report.operationsFailed == 0 {
		return
	}
	log(fmt.Sprintf("Episodes with required processing completed: %d", len(report.processedEpisodes)))
	log(fmt.Sprintf("Processing operations completed: %d", report.operationsCompleted))
	if report.operationsFailed > 0 {
		log(fmt.Sprintf("Processing operations failed: %d", report.operationsFailed))
	}
}

func (report *syncPreparationReport) logAcquisitionSummary(log func(string)) {
	candidateTotal := report.planned.CacheCandidates + report.lateCacheCandidates
	plannedDownloads := report.planned.DownloadsNeeded + report.lateDownloads
	if candidateTotal == 0 && plannedDownloads == 0 && report.cache == 0 && report.download == 0 {
		log("No media retrieval required")
		return
	}
	log(fmt.Sprintf("Cache candidates: %s", formatCountUnit(candidateTotal, "episode", "episodes")))
	log(fmt.Sprintf("Cache retrievals: %s", formatCountUnit(report.cache, "operation", "operations")))
	log(fmt.Sprintf("Network candidates: %s", formatCountUnit(plannedDownloads, "episode", "episodes")))
	log(fmt.Sprintf("Network downloads: %s", formatCountUnit(report.download, "operation", "operations")))
	log(fmt.Sprintf("Cache fallbacks: %s", formatCountUnit(report.cacheFallbacks, "operation", "operations")))
	if report.sharedMediaReuse > 0 {
		log(fmt.Sprintf("Shared-media reuse: %s", formatCountUnit(report.sharedMediaReuse, "episode", "episodes")))
	}
}

func (report *syncPreparationReport) RecordEpisodeSyncResult(result applicationdevice.EpisodeSyncResult, finalized bool) {
	report.episodesPreserved = result.Preserved
	if finalized {
		report.episodeResultsReady = true
		report.episodesUnavailable = result.Skipped - result.Preserved
	}
}

func (report *syncPreparationReport) logOutcomeSummary(log func(string)) {
	prepared := report.onDevice + report.repaired + report.cacheReady + report.downloadReady
	log(fmt.Sprintf("Prepared episodes: %d/%d", prepared, report.total))
	log(fmt.Sprintf("On-device episodes: %d", report.onDevice))
	log(fmt.Sprintf("Repaired episodes: %d", report.repaired))
	log(fmt.Sprintf("Prepared from cache: %d", report.cacheReady))
	log(fmt.Sprintf("Prepared from downloads: %d", report.downloadReady))
	if report.episodeResultsReady {
		if report.episodesPreserved > 0 {
			log(fmt.Sprintf("Existing media preserved: %s", formatCountUnit(report.episodesPreserved, "episode", "episodes")))
		}
		if report.episodesUnavailable > 0 {
			log(fmt.Sprintf("Episodes unavailable: %s", formatCountUnit(report.episodesUnavailable, "episode", "episodes")))
		}
	} else {
		if report.episodesPreserved > 0 {
			log(fmt.Sprintf("Existing media preserved: %s", formatCountUnit(report.episodesPreserved, "episode", "episodes")))
		}
		unresolved := max(0, report.skipped-report.episodesPreserved)
		if unresolved > 0 {
			log(fmt.Sprintf("Episodes unresolved: %s", formatCountUnit(unresolved, "episode", "episodes")))
		}
	}
	log(fmt.Sprintf("Skipped from cache: %d", report.skippedCache))
	log(fmt.Sprintf("Skipped from network: %d", report.skippedNetwork))
}
