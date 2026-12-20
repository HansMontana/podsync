package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

const progressRateSamplingInterval = 500 * time.Millisecond

func (progress *updateProgress) HandleRefresh(event applicationcatalog.RefreshProgress, sourceIDs map[int64]string) {
	progress.mu.Lock()
	defer progress.mu.Unlock()

	switch event.Stage {
	case applicationcatalog.RefreshStateLoadStarted:
		progress.setStageLocked("Loading feed state")
	case applicationcatalog.RefreshStateLoadCompleted:
		progress.snapshot.FeedStateLoaded = true
	case applicationcatalog.RefreshFetchStarted:
		progress.setStageLocked("Refreshing feeds")
		progress.snapshot.FeedTotal = event.Total
		progress.snapshot.FeedFetchStartedAt = time.Now()
		progress.feedTaskSlots = make(map[string]int)
		progress.completedFeeds = make(map[int]progressTask)
		progress.snapshot.FeedSlotCount = 0
		progress.snapshot.FeedRequestFailures = 0
		progress.snapshot.FeedApplyFailures = 0
		progress.sourceIDs = cloneSourceIDs(sourceIDs)
	case applicationcatalog.RefreshFeedStarted:
		label := event.FeedName
		if label == "" {
			label = progress.sourceLabelLocked(event.FeedID)
		}
		id := fmt.Sprint(event.FeedID)
		slot := assignProgressSlot(progress.feedTaskSlots, id)
		delete(progress.completedFeeds, slot)
		progress.snapshot.FeedSlotCount = max(progress.snapshot.FeedSlotCount, slot+1)
		progress.activeFeeds[event.FeedID] = progressTask{ID: id, Label: logging.SanitizeDiagnostic(label), StartedAt: time.Now(), Slot: slot}
	case applicationcatalog.RefreshFeedCompleted:
		if task, exists := progress.activeFeeds[event.FeedID]; exists {
			task.CompletedAt = time.Now()
			task.Result = "fetch/parse complete"
			if event.Err != nil {
				task.Result = "fetch/parse failed"
				task.Warning = true
			}
			progress.completedFeeds[task.Slot] = task
		}
		delete(progress.activeFeeds, event.FeedID)
		delete(progress.feedTaskSlots, fmt.Sprint(event.FeedID))
		progress.snapshot.FeedsCompleted = event.Completed
		if event.Total > 0 && event.Completed >= event.Total {
			progress.snapshot.FeedFetchCompletedAt = time.Now()
			progress.completedFeeds = make(map[int]progressTask)
		}
		if event.Err != nil {
			progress.snapshot.FeedFailures++
			progress.snapshot.FeedRequestFailures++
			progress.addWarningLocked(fmt.Sprintf("Feed refresh failed: %s: %v", progress.sourceLabelLocked(event.FeedID), event.Err))
		}
	case applicationcatalog.RefreshFeedApplyFailed:
		progress.snapshot.FeedFailures++
		progress.snapshot.FeedApplyFailures++
		progress.addWarningLocked(fmt.Sprintf("Feed application failed: %s: %v", progress.sourceLabelLocked(event.FeedID), event.Err))
	case applicationcatalog.RefreshApplyStarted:
		progress.snapshot.FeedApplyStarted = true
		progress.setStageLocked("Applying feed results")
	case applicationcatalog.RefreshApplyCompleted:
		progress.snapshot.FeedApplyStarted = true
		progress.snapshot.FeedApplyComplete = true
		result := "Complete"
		if progress.snapshot.FeedApplyFailures > 0 {
			result = formatCountUnit(progress.snapshot.FeedApplyFailures, "application failure", "application failures")
		}
		progress.completePhaseLocked("Apply feed results", result, progress.snapshot.FeedApplyFailures)
	case applicationcatalog.RefreshSaveStarted:
		progress.setStageLocked("Saving feed state")
		progress.snapshot.CatalogSaveState = "saving"
	case applicationcatalog.RefreshSaveCompleted:
		progress.snapshot.CatalogSaveState = "saved"
		progress.completePhaseLocked("Save catalog", "Saved", 0)
	case applicationcatalog.RefreshSaveSkipped:
		progress.snapshot.CatalogSaveState = "skipped"
		progress.completePhaseLocked("Save catalog", "Skipped", 0)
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
		if progress.snapshot.ComparisonStartedAt.IsZero() {
			progress.snapshot.ComparisonStartedAt = time.Now()
		}
		progress.snapshot.Compared = event.Completed
		progress.snapshot.ComparisonTotal = event.Total
		progress.setStageLocked("Comparing selected media")
		if event.Episode.Title != "" {
			progress.snapshot.CurrentComparison = terminalEpisodeLabel(event.Episode, feedNames)
		}
	case applicationdevice.PreparationComparisonItemStarted:
		progress.snapshot.CurrentComparison = terminalEpisodeLabel(event.Episode, feedNames)
		progress.setStageLocked("Comparing selected media")
	case applicationdevice.PreparationCompared:
		progress.snapshot.Plan = event.Summary
		progress.snapshot.Compared = event.Total
		progress.snapshot.ComparisonTotal = event.Total
		progress.snapshot.ComparisonComplete = true
		progress.snapshot.ComparisonCompletedAt = time.Now()
		progress.completePhaseLocked("Compare selected episodes", fmt.Sprintf("%s/%s", formatCount(progress.snapshot.Compared), formatCount(progress.snapshot.ComparisonTotal)), 0)
		progress.setStageLocked("Preparing media")
	case applicationdevice.PreparationMediaValidationStarted:
		progress.snapshot.CurrentComparisonOperation = "validating existing media"
		progress.snapshot.CurrentComparison = label
	case applicationdevice.PreparationMediaValidationCompleted:
		progress.snapshot.CurrentComparisonOperation = ""
	case applicationdevice.PreparationSignatureSaveStarted:
		progress.snapshot.SignatureState = "saving"
	case applicationdevice.PreparationSignatureSaveCompleted:
		if event.Err != nil {
			progress.snapshot.SignatureState = "failed"
		} else {
			progress.snapshot.SignatureState = "saved"
		}
	case applicationdevice.PreparationRevalidationStarted:
		progress.setStageLocked("Rechecking existing media")
	case applicationdevice.PreparationRevalidationCompleted:
		progress.setStageLocked("Preparing media")
	case applicationdevice.PreparationReclassified:
		switch event.Action {
		case applicationdevice.PreparationCache:
			progress.snapshot.LateCacheCandidates++
		case applicationdevice.PreparationDownload:
			progress.snapshot.LateDownloads++
		}
	case applicationdevice.PreparationAcquisitionQueued:
		progress.beginPreparationBatchLocked()
		progress.queuedAcquisitions[identity] = struct{}{}
	case applicationdevice.PreparationAcquisitionStarted:
		progress.beginPreparationBatchLocked()
		delete(progress.queuedAcquisitions, identity)
		slot := assignProgressSlot(progress.acquisitionSlots, identity)
		delete(progress.completedAcquisitions, slot)
		progress.snapshot.AcquisitionSlotCount = max(progress.snapshot.AcquisitionSlotCount, slot+1)
		progress.activeAcquisitions[identity] = progressTask{ID: identity, Label: label, Operation: "acquiring media", StartedAt: time.Now(), Slot: slot}
	case applicationdevice.PreparationAcquisitionCompleted:
		delete(progress.queuedAcquisitions, identity)
		if task, exists := progress.activeAcquisitions[identity]; exists {
			task.Operation = "preparing media"
			progress.activeAcquisitions[identity] = task
		}
	case applicationdevice.PreparationAcquisitionWorkerCompleted:
		progress.completeAcquisitionWorkerLocked(identity, event)
	case applicationdevice.PreparationCacheRetrievalStarted:
		slot := assignProgressSlot(progress.acquisitionSlots, identity)
		delete(progress.completedAcquisitions, slot)
		progress.snapshot.AcquisitionSlotCount = max(progress.snapshot.AcquisitionSlotCount, slot+1)
		progress.activeCache[identity] = progressTask{ID: identity, Label: label, Operation: "retrieving from cache", StartedAt: time.Now(), Slot: slot}
	case applicationdevice.PreparationCacheRetrievalCompleted:
		delete(progress.activeCache, identity)
		if event.Err == nil {
			progress.snapshot.CacheRetrieved++
		} else {
			progress.snapshot.CacheRetrievalFailures++
		}
	case applicationdevice.PreparationDownloadStarted:
		slot := assignProgressSlot(progress.acquisitionSlots, identity)
		delete(progress.completedAcquisitions, slot)
		progress.snapshot.AcquisitionSlotCount = max(progress.snapshot.AcquisitionSlotCount, slot+1)
		progress.activeDownloads[identity] = progressTask{ID: identity, Label: label, Operation: "downloading", StartedAt: time.Now(), Slot: slot}
	case applicationdevice.PreparationDownloadProgress:
		task, exists := progress.activeDownloads[identity]
		if !exists {
			slot := assignProgressSlot(progress.acquisitionSlots, identity)
			progress.snapshot.AcquisitionSlotCount = max(progress.snapshot.AcquisitionSlotCount, slot+1)
			task = progressTask{ID: identity, Label: label, Operation: "downloading", StartedAt: time.Now(), Slot: slot}
		}
		if event.Bytes > task.Bytes {
			progress.snapshot.NetworkBytesReceived += event.Bytes - task.Bytes
			task.Bytes = event.Bytes
		}
		task.TotalBytes = event.TotalBytes
		now := time.Now()
		if task.LastSampleAt.IsZero() {
			task.LastSampleAt = now
			task.LastSampleBytes = task.Bytes
		} else if elapsed := now.Sub(task.LastSampleAt); elapsed >= progressRateSamplingInterval {
			if delta := task.Bytes - task.LastSampleBytes; delta > 0 {
				task.BytesPerSecond = float64(delta) / elapsed.Seconds()
				task.LastSampleBytes = task.Bytes
				task.LastSampleAt = now
			}
		}
		if progress.networkRateAt.IsZero() {
			progress.networkRateAt = now
			progress.networkRateBytes = progress.snapshot.NetworkBytesReceived
		} else if elapsed := now.Sub(progress.networkRateAt); elapsed >= progressRateSamplingInterval {
			if delta := progress.snapshot.NetworkBytesReceived - progress.networkRateBytes; delta > 0 {
				progress.snapshot.NetworkBytesPerSecond = float64(delta) / elapsed.Seconds()
				progress.snapshot.NetworkRateSampleAt = now
				progress.networkRateBytes = progress.snapshot.NetworkBytesReceived
				progress.networkRateAt = now
			}
		}
		progress.activeDownloads[identity] = task
	case applicationdevice.PreparationDownloadCompleted:
		if download, exists := progress.activeDownloads[identity]; exists {
			if acquisition, exists := progress.activeAcquisitions[identity]; exists {
				acquisition.Bytes = download.Bytes
				acquisition.TotalBytes = download.TotalBytes
				acquisition.BytesPerSecond = download.BytesPerSecond
				acquisition.LastSampleAt = download.LastSampleAt
				progress.activeAcquisitions[identity] = acquisition
			}
		}
		delete(progress.activeDownloads, identity)
		if event.Err == nil {
			progress.snapshot.NetworkDownloaded++
		} else {
			progress.snapshot.NetworkDownloadFailures++
		}
	case applicationdevice.PreparationAcquired:
		if event.SharedAcquisition {
			progress.snapshot.SharedMediaReuse++
		}
	case applicationdevice.PreparationProcessingQueued:
		key := processingReportKey{episode: identity, operation: event.Operation}
		progress.processingAttempted[identity] = struct{}{}
		progress.waitingProcessing[key] = progressTask{ID: identity + ":" + string(event.Operation), Label: label, Operation: string(event.Operation), StartedAt: time.Now()}
	case applicationdevice.PreparationProcessingStarted:
		key := processingReportKey{episode: identity, operation: event.Operation}
		delete(progress.waitingProcessing, key)
		started := time.Now()
		progress.activeProcessing[key] = progressTask{ID: identity + ":" + string(event.Operation), Label: label, Operation: string(event.Operation), StartedAt: started, OuterStartedAt: started}
	case applicationdevice.PreparationProcessingDetail:
		key := processingReportKey{episode: identity, operation: event.Operation}
		if task, exists := progress.activeProcessing[key]; exists {
			if event.DetailStarted {
				task.Detail = event.Detail
				task.Operation = event.Detail
				task.StartedAt = time.Now()
			} else {
				task.Detail = ""
				task.Operation = string(event.Operation)
				task.StartedAt = task.OuterStartedAt
			}
			progress.activeProcessing[key] = task
		}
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
	case applicationdevice.PreparationEpisodeFailed:
		if _, exists := progress.terminalEpisodes[identity]; !exists {
			progress.terminalEpisodes[identity] = struct{}{}
			progress.snapshot.EpisodesFailed++
		}
	}
	progress.clearCompletedAcquisitionsIfDoneLocked()
	progress.snapshot.AcquisitionWaitingEpisodes = len(progress.queuedAcquisitions)
	progress.snapshot.ProcessingWaiting = len(progress.waitingProcessing)
	progress.snapshot.ProcessingEpisodesComplete = len(progress.processedEpisodes)
}

func (progress *updateProgress) completeAcquisitionWorkerLocked(identity string, event applicationdevice.PreparationEvent) {
	task, exists := progress.activeAcquisitions[identity]
	if !exists {
		return
	}
	task.CompletedAt = time.Now()
	if event.Err != nil {
		task.Result = "warning"
		task.Warning = true
	} else {
		task.Result = "done"
	}
	progress.completedAcquisitions[task.Slot] = task
	delete(progress.queuedAcquisitions, identity)
	delete(progress.activeAcquisitions, identity)
	delete(progress.activeDownloads, identity)
	delete(progress.activeCache, identity)
	delete(progress.acquisitionSlots, identity)
	if len(progress.activeAcquisitions) == 0 && len(progress.queuedAcquisitions) == 0 {
		progress.completedAcquisitions = make(map[int]progressTask)
	}
}

func (progress *updateProgress) clearCompletedAcquisitionsIfDoneLocked() {
	if progress.snapshot.Selected > 0 && len(progress.terminalEpisodes) >= progress.snapshot.Selected {
		progress.completedAcquisitions = make(map[int]progressTask)
	}
}

func (progress *updateProgress) AddWarning(message string) {
	progress.mu.Lock()
	progress.addWarningLocked(message)
	progress.mu.Unlock()
}

func (progress *updateProgress) addWarningLocked(message string) {
	message = logging.SanitizeTerminalText(logging.SanitizeDiagnostic(strings.Join(strings.Fields(message), " ")))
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
	command := "Update"
	if progress.snapshot.SyncMode {
		command = "Sync"
	} else if progress.snapshot.RefreshMode {
		command = "Refresh"
	} else if progress.snapshot.VerifyMode {
		command = "Verify"
	}
	if err == nil {
		progress.snapshot.Outcome = command + " complete"
	} else if commandExitCode(err) == 2 {
		progress.snapshot.Outcome = command + " completed with warnings"
		progress.snapshot.FinalError = logging.SanitizeDiagnostic(err.Error())
	} else if errors.Is(err, context.Canceled) {
		progress.snapshot.Outcome = command + " cancelled"
		progress.snapshot.FinalError = logging.SanitizeDiagnostic(err.Error())
	} else {
		progress.snapshot.Outcome = command + " failed"
		progress.snapshot.FinalError = logging.SanitizeDiagnostic(err.Error())
	}
	if progress.snapshot.CatalogSaveState == "saving" {
		progress.snapshot.CatalogSaveState = "not confirmed"
	}
	progress.snapshot.ProcessingEpisodesComplete = len(progress.processedEpisodes)
	progress.snapshot.ProcessingWaiting = len(progress.waitingProcessing)
	progress.snapshot.EpisodesIncomplete = max(0, progress.snapshot.Selected-len(progress.terminalEpisodes))
	progress.mu.Unlock()
}

func (progress *updateProgress) Snapshot() updateProgressSnapshot {
	progress.mu.RLock()
	snapshot := progress.snapshot
	snapshot.CompletedPhases = append([]completedProgressPhase(nil), progress.snapshot.CompletedPhases...)
	snapshot.ActiveFeeds = sortedProgressTasks(progress.activeFeeds)
	snapshot.CompletedFeeds = sortedSlotTasks(progress.completedFeeds)
	if snapshot.FeedTotal > snapshot.FeedsCompleted && len(snapshot.ActiveFeeds) > 0 && snapshot.FeedSlotCount > 0 {
		active := make([]progressTask, snapshot.FeedSlotCount)
		for _, task := range snapshot.ActiveFeeds {
			if task.Slot >= 0 && task.Slot < len(active) {
				active[task.Slot] = task
			}
		}
		snapshot.ActiveFeeds = active
	}
	snapshot.ActiveAcquisitions = sortedStringTasks(progress.activeAcquisitions)
	snapshot.CompletedAcquisitions = sortedSlotTasks(progress.completedAcquisitions)
	snapshot.ActiveDownloads = sortedStringTasks(progress.activeDownloads)
	snapshot.ActiveCacheRetrievals = sortedStringTasks(progress.activeCache)
	snapshot.ActiveProcessing = sortedProcessingTasks(progress.activeProcessing)
	snapshot.AcquisitionWaitingEpisodes = len(progress.queuedAcquisitions)
	snapshot.ProcessingWaiting = len(progress.waitingProcessing)
	snapshot.AcquisitionSlotCount = progress.snapshot.AcquisitionSlotCount
	snapshot.ProcessingEpisodesComplete = len(progress.processedEpisodes)
	snapshot.WarningExamples = append([]string(nil), progress.snapshot.WarningExamples...)
	progress.mu.RUnlock()
	return snapshot
}

func sortedSlotTasks(tasks map[int]progressTask) []progressTask {
	result := make([]progressTask, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, task)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Slot < result[j].Slot })
	return result
}

func sortedProgressTasks(tasks map[int64]progressTask) []progressTask {
	result := make([]progressTask, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, task)
	}
	sortProgressTasks(result)
	return result
}

func sortedStringTasks(tasks map[string]progressTask) []progressTask {
	result := make([]progressTask, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, task)
	}
	sortProgressTasks(result)
	return result
}

func sortedProcessingTasks(tasks map[processingReportKey]progressTask) []progressTask {
	result := make([]progressTask, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, task)
	}
	sortProgressTasks(result)
	return result
}

func sortProgressTasks(tasks []progressTask) {
	sort.SliceStable(tasks, func(i, j int) bool {
		if tasks[i].Slot != tasks[j].Slot {
			return tasks[i].Slot < tasks[j].Slot
		}
		if tasks[i].ID != tasks[j].ID && tasks[i].ID != "" && tasks[j].ID != "" {
			return tasks[i].ID < tasks[j].ID
		}
		if tasks[i].Label != tasks[j].Label {
			return tasks[i].Label < tasks[j].Label
		}
		if tasks[i].Operation != tasks[j].Operation {
			return tasks[i].Operation < tasks[j].Operation
		}
		return tasks[i].StartedAt.Before(tasks[j].StartedAt)
	})
}

func terminalEpisodeLabel(episode catalog.Episode, feedNames map[int64]string) string {
	return logging.SanitizeTerminalText(logging.SanitizeDiagnostic(episodeLabel(episode, feedNames)))
}
