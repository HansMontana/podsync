package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func (progress *updateProgress) HandleRefresh(event applicationcatalog.RefreshProgress, sourceIDs map[int64]string) {
	progress.mu.Lock()
	defer progress.mu.Unlock()

	switch event.Stage {
	case applicationcatalog.RefreshStateLoadStarted:
		progress.snapshot.Stage = "Loading feed state"
	case applicationcatalog.RefreshStateLoadCompleted:
		progress.snapshot.FeedStateLoaded = true
	case applicationcatalog.RefreshFetchStarted:
		progress.snapshot.Stage = "Refreshing feeds"
		progress.snapshot.FeedTotal = event.Total
		progress.sourceIDs = cloneSourceIDs(sourceIDs)
	case applicationcatalog.RefreshFeedStarted:
		progress.activeFeeds[event.FeedID] = progressTask{Label: progress.sourceLabelLocked(event.FeedID), StartedAt: time.Now()}
	case applicationcatalog.RefreshFeedCompleted:
		delete(progress.activeFeeds, event.FeedID)
		progress.snapshot.FeedsCompleted = event.Completed
		if event.Err != nil {
			progress.snapshot.FeedFailures++
			progress.addWarningLocked(fmt.Sprintf("Feed refresh failed: %s: %v", progress.sourceLabelLocked(event.FeedID), event.Err))
		}
	case applicationcatalog.RefreshApplyStarted:
		progress.snapshot.Stage = "Applying feed results"
	case applicationcatalog.RefreshApplyCompleted:
		progress.snapshot.FeedApplyComplete = true
	case applicationcatalog.RefreshSaveStarted:
		progress.snapshot.Stage = "Saving feed state"
		progress.snapshot.CatalogSaveState = "saving"
	case applicationcatalog.RefreshSaveCompleted:
		progress.snapshot.CatalogSaveState = "saved"
	case applicationcatalog.RefreshSaveSkipped:
		progress.snapshot.CatalogSaveState = "unchanged"
	}
}

func cloneSourceIDs(sourceIDs map[int64]string) map[int64]string {
	copy := make(map[int64]string, len(sourceIDs))
	for id, source := range sourceIDs {
		copy[id] = source
	}
	return copy
}

func (progress *updateProgress) sourceLabelLocked(feedID int64) string {
	if source := progress.sourceIDs[feedID]; source != "" {
		return logging.SanitizeDiagnostic(source)
	}
	return fmt.Sprintf("feed %d", feedID)
}

func (progress *updateProgress) HandlePreparation(event applicationdevice.PreparationEvent, feedNames map[int64]string) {
	progress.mu.Lock()
	defer progress.mu.Unlock()

	identity := event.Episode.IdentityKey()
	label := terminalEpisodeLabel(event.Episode, feedNames)
	switch event.Stage {
	case applicationdevice.PreparationComparing:
		progress.snapshot.Compared = event.Completed
		progress.snapshot.ComparisonTotal = event.Total
		progress.snapshot.Stage = "Comparing selected media"
	case applicationdevice.PreparationCompared:
		progress.snapshot.Plan = event.Summary
		progress.snapshot.ComparisonComplete = true
		progress.snapshot.Stage = "Preparing media"
	case applicationdevice.PreparationRevalidationStarted:
		progress.snapshot.Stage = "Rechecking existing media"
	case applicationdevice.PreparationRevalidationCompleted:
		progress.snapshot.Stage = "Preparing media"
	case applicationdevice.PreparationReclassified:
		switch event.Action {
		case applicationdevice.PreparationCache:
			progress.snapshot.LateCacheCandidates++
		case applicationdevice.PreparationDownload:
			progress.snapshot.LateDownloads++
		}
	case applicationdevice.PreparationAcquisitionQueued:
		progress.queuedAcquisitions[identity] = struct{}{}
	case applicationdevice.PreparationAcquisitionStarted:
		delete(progress.queuedAcquisitions, identity)
		progress.activeAcquisitions[identity] = progressTask{Label: label, Operation: "acquiring media", StartedAt: time.Now()}
	case applicationdevice.PreparationAcquisitionCompleted:
		delete(progress.queuedAcquisitions, identity)
		delete(progress.activeAcquisitions, identity)
	case applicationdevice.PreparationCacheRetrievalStarted:
		progress.activeCache[identity] = progressTask{Label: label, Operation: "retrieving from cache", StartedAt: time.Now()}
	case applicationdevice.PreparationCacheRetrievalCompleted:
		delete(progress.activeCache, identity)
		if event.Err == nil {
			progress.snapshot.CacheRetrieved++
		}
	case applicationdevice.PreparationDownloadStarted:
		progress.activeDownloads[identity] = progressTask{Label: label, Operation: "downloading", StartedAt: time.Now()}
	case applicationdevice.PreparationDownloadCompleted:
		delete(progress.activeDownloads, identity)
		if event.Err == nil {
			progress.snapshot.NetworkDownloaded++
		}
	case applicationdevice.PreparationAcquired:
		if event.SharedAcquisition {
			progress.snapshot.SharedMediaReuse++
		}
	case applicationdevice.PreparationProcessingQueued:
		key := processingReportKey{episode: identity, operation: event.Operation}
		progress.processingAttempted[identity] = struct{}{}
		progress.waitingProcessing[key] = progressTask{Label: label, Operation: string(event.Operation), StartedAt: time.Now()}
	case applicationdevice.PreparationProcessingStarted:
		key := processingReportKey{episode: identity, operation: event.Operation}
		delete(progress.waitingProcessing, key)
		progress.activeProcessing[key] = progressTask{Label: label, Operation: string(event.Operation), StartedAt: time.Now()}
	case applicationdevice.PreparationProcessingCompleted:
		key := processingReportKey{episode: identity, operation: event.Operation}
		delete(progress.waitingProcessing, key)
		delete(progress.activeProcessing, key)
		if event.Err != nil {
			progress.snapshot.ProcessingOperationsFailed++
			progress.processingFailed[identity] = struct{}{}
			progress.addWarningLocked(fmt.Sprintf("Media processing failed: %s: %v", label, event.Err))
		} else {
			progress.snapshot.ProcessingOperationsDone++
		}
	case applicationdevice.PreparationProcessingCancelled:
		key := processingReportKey{episode: identity, operation: event.Operation}
		delete(progress.waitingProcessing, key)
	case applicationdevice.PreparationEpisodeReady:
		if _, exists := progress.terminalEpisodes[identity]; exists {
			return
		}
		progress.terminalEpisodes[identity] = struct{}{}
		if _, attempted := progress.processingAttempted[identity]; attempted {
			if _, failed := progress.processingFailed[identity]; !failed {
				progress.processedEpisodes[identity] = struct{}{}
			}
		}
		switch event.Action {
		case applicationdevice.PreparationOnDevice:
			progress.snapshot.ReadyOnDevice++
		case applicationdevice.PreparationRepair:
			progress.snapshot.ReadyRepaired++
		case applicationdevice.PreparationCache:
			progress.snapshot.ReadyCache++
		case applicationdevice.PreparationDownload:
			progress.snapshot.ReadyNetwork++
		}
	case applicationdevice.PreparationEpisodeSkipped:
		if _, exists := progress.terminalEpisodes[identity]; exists {
			return
		}
		progress.terminalEpisodes[identity] = struct{}{}
		progress.snapshot.EpisodesSkipped++
		if event.Err != nil {
			progress.addWarningLocked(fmt.Sprintf("Episode unavailable: %s: %v", label, event.Err))
		}
	case applicationdevice.PreparationEpisodeFailed:
		if _, exists := progress.terminalEpisodes[identity]; !exists {
			progress.terminalEpisodes[identity] = struct{}{}
			progress.snapshot.EpisodesFailed++
		}
	}
	progress.snapshot.AcquisitionWaitingEpisodes = len(progress.queuedAcquisitions)
	progress.snapshot.ProcessingWaiting = len(progress.waitingProcessing)
	progress.snapshot.ProcessingEpisodesComplete = len(progress.processedEpisodes)
}

func (progress *updateProgress) HandleFile(event applicationdevice.FileProgress) {
	progress.mu.Lock()
	defer progress.mu.Unlock()
	key := updateFileProgressKey{phase: event.Phase, batch: event.Batch}
	current := progress.fileProgress[key]
	if current.startedAt.IsZero() {
		current.startedAt = time.Now()
	}
	if event.Total > current.total {
		current.total = event.Total
	}
	if event.Completed > current.completed {
		current.completed = event.Completed
	}
	if event.Completed == 0 {
		current.relative = ""
	} else if event.Relative != "" {
		current.relative = event.Relative
	}
	progress.fileProgress[key] = current
	progress.snapshot.Stage = fileProgressLabel(event.Phase)
	progress.snapshot.CurrentCopy = current.relative
	progress.snapshot.CurrentBatch = event.Batch
	progress.snapshot.CurrentBatchStartedAt = current.startedAt
	progress.recalculateFileProgressLocked()
}

func fileProgressLabel(phase string) string {
	switch phase {
	case "copy":
		return "Transferring media to the iPod"
	case "playlist":
		return "Updating playlists"
	case "delete":
		return "Reconciling managed files"
	default:
		return "Applying device files"
	}
}

func (progress *updateProgress) recalculateFileProgressLocked() {
	progress.snapshot.CopiesCompleted = 0
	progress.snapshot.CopiesTotal = 0
	progress.snapshot.PlaylistsWritten = 0
	progress.snapshot.PlaylistsTotal = 0
	progress.snapshot.DeletesCompleted = 0
	progress.snapshot.DeletesTotal = 0
	progress.snapshot.BatchCopiesCompleted = 0
	progress.snapshot.BatchCopiesTotal = 0
	progress.snapshot.BatchPlaylistsCompleted = 0
	progress.snapshot.BatchPlaylistsTotal = 0
	progress.snapshot.BatchDeletesCompleted = 0
	progress.snapshot.BatchDeletesTotal = 0
	for key, value := range progress.fileProgress {
		switch key.phase {
		case "copy":
			progress.snapshot.CopiesCompleted += value.completed
			progress.snapshot.CopiesTotal += value.total
			if key.batch == progress.snapshot.CurrentBatch {
				progress.snapshot.BatchCopiesCompleted = value.completed
				progress.snapshot.BatchCopiesTotal = value.total
			}
		case "playlist":
			progress.snapshot.PlaylistsWritten += value.completed
			progress.snapshot.PlaylistsTotal += value.total
			if key.batch == progress.snapshot.CurrentBatch {
				progress.snapshot.BatchPlaylistsCompleted = value.completed
				progress.snapshot.BatchPlaylistsTotal = value.total
			}
		case "delete":
			progress.snapshot.DeletesCompleted += value.completed
			progress.snapshot.DeletesTotal += value.total
			if key.batch == progress.snapshot.CurrentBatch {
				progress.snapshot.BatchDeletesCompleted = value.completed
				progress.snapshot.BatchDeletesTotal = value.total
			}
		}
	}
}

func (progress *updateProgress) AddWarning(message string) {
	progress.mu.Lock()
	progress.addWarningLocked(message)
	progress.mu.Unlock()
}

func (progress *updateProgress) addWarningLocked(message string) {
	message = logging.SanitizeTerminalText(strings.Join(strings.Fields(message), " "))
	if message == "" {
		return
	}
	if _, exists := progress.warningExamplesSeen[message]; exists {
		return
	}
	if len(progress.warningExamplesSeen) < 128 {
		progress.warningExamplesSeen[message] = struct{}{}
	}
	progress.snapshot.Warnings++
	if len(progress.snapshot.WarningExamples) < 3 {
		progress.snapshot.WarningExamples = append(progress.snapshot.WarningExamples, message)
	}
}

func (progress *updateProgress) Finish(err error) {
	progress.mu.Lock()
	progress.snapshot.Finished = true
	progress.snapshot.Duration = time.Since(progress.snapshot.StartedAt)
	if err == nil {
		progress.snapshot.Outcome = "Update complete"
	} else if commandExitCode(err) == 2 {
		progress.snapshot.Outcome = "Update completed with warnings"
		progress.snapshot.FinalError = logging.SanitizeDiagnostic(err.Error())
	} else {
		progress.snapshot.Outcome = "Update failed"
		progress.snapshot.FinalError = logging.SanitizeDiagnostic(err.Error())
	}
	progress.snapshot.ProcessingEpisodesComplete = len(progress.processedEpisodes)
	progress.snapshot.ProcessingWaiting = len(progress.waitingProcessing)
	progress.mu.Unlock()
}

func (progress *updateProgress) Snapshot() updateProgressSnapshot {
	progress.mu.RLock()
	snapshot := progress.snapshot
	snapshot.ActiveFeeds = sortedProgressTasks(progress.activeFeeds)
	snapshot.ActiveAcquisitions = sortedStringTasks(progress.activeAcquisitions)
	snapshot.ActiveDownloads = sortedStringTasks(progress.activeDownloads)
	snapshot.ActiveCacheRetrievals = sortedStringTasks(progress.activeCache)
	snapshot.ActiveProcessing = sortedProcessingTasks(progress.activeProcessing)
	snapshot.AcquisitionWaitingEpisodes = len(progress.queuedAcquisitions)
	snapshot.ProcessingWaiting = len(progress.waitingProcessing)
	snapshot.ProcessingEpisodesComplete = len(progress.processedEpisodes)
	snapshot.WarningExamples = append([]string(nil), progress.snapshot.WarningExamples...)
	progress.mu.RUnlock()
	return snapshot
}

func sortedProgressTasks(tasks map[int64]progressTask) []progressTask {
	result := make([]progressTask, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, task)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Label < result[j].Label })
	return result
}

func sortedStringTasks(tasks map[string]progressTask) []progressTask {
	result := make([]progressTask, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, task)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Label < result[j].Label })
	return result
}

func sortedProcessingTasks(tasks map[processingReportKey]progressTask) []progressTask {
	result := make([]progressTask, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, task)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Label == result[j].Label {
			return result[i].Operation < result[j].Operation
		}
		return result[i].Label < result[j].Label
	})
	return result
}

func terminalEpisodeLabel(episode catalog.Episode, feedNames map[int64]string) string {
	return logging.SanitizeTerminalText(episodeLabel(episode, feedNames))
}
