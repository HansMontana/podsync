package main

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
)

type updateRowState uint8

const (
	updateRowActive updateRowState = iota
	updateRowComplete
	updateRowWarning
	updateRowFatal
	updateRowPending
)

type updateProgressRow struct {
	key          string
	state        updateRowState
	phase        string
	label        string
	count        string
	rate         string
	elapsed      time.Duration
	fraction     float64
	hasProgress  bool
	verification bool
	verifyState  string
	priority     int
	order        int
	spacer       bool
}

func renderUpdateProgress(snapshot updateProgressSnapshot, width, height int, activity string, bar progress.Model, colors, unicode bool) string {
	if width < 1 {
		width = 80
	}
	if height < 1 {
		height = 24
	}
	separator := progressSeparator(unicode)
	if snapshot.Finished {
		summary := "Final update summary follows"
		if snapshot.RefreshMode {
			summary = "Final refresh summary follows"
		} else if snapshot.SyncMode {
			summary = "Final sync summary follows"
		} else if snapshot.VerifyMode {
			summary = "Final verification summary follows"
		}
		return joinProgressLines([]string{summary}, width, height, unicode)
	}
	device := snapshot.Device
	if device == "" {
		device = "iPod"
	}
	activityName := "Updating"
	if snapshot.RefreshMode {
		activityName = "Refreshing"
	} else if snapshot.SyncMode {
		activityName = "Syncing"
	} else if snapshot.VerifyMode {
		activityName = "Verifying"
	}
	header := styled("podsync"+separator+activityName+" "+device, "cyan", true, colors)
	if !snapshot.StartedAt.IsZero() {
		header = alignProgressHeader(header, elapsed(time.Since(snapshot.StartedAt)), width, unicode)
	}
	lines := []string{header}
	stage := snapshot.Stage
	if stage == "" {
		stage = "Working"
	}
	stageStarted := snapshot.StageStartedAt
	if stageStarted.IsZero() {
		stageStarted = snapshot.StartedAt
	}
	lines = append(lines, fmt.Sprintf("%s %s  %s", activity, stage, elapsed(elapsedSince(stageStarted, time.Time{}))))
	rows := fitUpdateRows(updateProgressRows(snapshot), height-len(lines))
	lines = append(lines, renderUpdateRows(rows, width, activity, bar, colors, unicode)...)
	return joinProgressLines(lines, width, height, unicode)
}

func updateProgressRows(snapshot updateProgressSnapshot) []updateProgressRow {
	rows := make([]updateProgressRow, 0, 24)
	add := func(row updateProgressRow) {
		row.order = len(rows)
		if row.key == "" {
			row.key = row.phase + ":" + row.label
		}
		rows = append(rows, row)
	}
	stateRow := func(complete bool) updateRowState {
		if complete {
			return updateRowComplete
		}
		return updateRowActive
	}

	if !snapshot.DeviceReady {
		add(updateProgressRow{state: updateRowActive, phase: "Discover", label: "mounted device", priority: 2})
	} else if !snapshot.VerifyMode && !snapshot.DeviceConfigReady {
		add(updateProgressRow{state: updateRowActive, phase: "Device config", label: "loading", priority: 2})
	} else if !snapshot.RefreshMode && !snapshot.VerifyMode && !snapshot.PlaybackReady && snapshot.Selected == 0 {
		add(updateProgressRow{state: updateRowActive, phase: "Rockbox", label: "loading playback state", priority: 2})
	}

	if snapshot.FeedTotal > 0 && !snapshot.RefreshReportReady {
		state := updateRowActive
		if snapshot.FeedsCompleted >= snapshot.FeedTotal {
			state = updateRowComplete
			if snapshot.FeedRequestFailures > 0 {
				state = updateRowWarning
			}
		}
		elapsedTime := elapsedSince(snapshot.FeedFetchStartedAt, snapshot.FeedFetchCompletedAt)
		add(updateProgressRow{
			key:   "feed-fetch",
			state: state, phase: "Fetch feeds", label: "source requests",
			count:   fmt.Sprintf("%s/%s", formatCount(snapshot.FeedsCompleted), formatCount(snapshot.FeedTotal)),
			elapsed: elapsedTime, fraction: float64(snapshot.FeedsCompleted) / float64(snapshot.FeedTotal),
			hasProgress: true, priority: 2,
		})
		if snapshot.FeedsCompleted < snapshot.FeedTotal {
			if snapshot.FeedSlotCount == 0 {
				for _, task := range snapshot.ActiveFeeds {
					if task.ID != "" || task.Label != "" {
						add(feedProgressRow(task, updateRowActive, "fetching"))
					}
				}
				for _, task := range snapshot.CompletedFeeds {
					add(feedProgressRow(task, updateRowComplete, task.Result))
				}
			} else {
				feedsBySlot := make(map[int]progressTask, len(snapshot.ActiveFeeds)+len(snapshot.CompletedFeeds))
				for _, task := range snapshot.ActiveFeeds {
					if task.ID != "" {
						feedsBySlot[task.Slot] = task
					}
				}
				for _, task := range snapshot.CompletedFeeds {
					feedsBySlot[task.Slot] = task
				}
				for slot := 0; slot < snapshot.FeedSlotCount; slot++ {
					task, exists := feedsBySlot[slot]
					if !exists {
						add(updateProgressRow{spacer: true, priority: 3})
						continue
					}
					state := updateRowActive
					count := "fetching"
					if !task.CompletedAt.IsZero() {
						state = updateRowComplete
						if task.Warning {
							state = updateRowWarning
						}
						count = task.Result
					}
					add(feedProgressRow(task, state, count))
				}
			}
		}
		if snapshot.FeedApplyStarted && !snapshot.FeedApplyComplete {
			add(updateProgressRow{state: updateRowActive, phase: "Apply feeds", label: "fetched results", priority: 2})
		}
		if snapshot.CatalogSaveState == "saving" {
			add(updateProgressRow{state: updateRowActive, phase: "Save catalog", label: snapshot.CatalogSaveState, priority: 2})
		}
	}

	if snapshot.ComparisonTotal > 0 && !snapshot.ComparisonComplete {
		label := snapshot.CurrentComparison
		if label == "" {
			label = "selected episodes"
		}
		if snapshot.CurrentComparisonOperation != "" {
			label = snapshot.CurrentComparisonOperation + ": " + label
		}
		add(updateProgressRow{
			key:   "comparison",
			state: updateRowActive, phase: "Compare", label: label,
			count:    fmt.Sprintf("%s/%s", formatCount(snapshot.Compared), formatCount(snapshot.ComparisonTotal)),
			elapsed:  elapsedSince(snapshot.ComparisonStartedAt, snapshot.ComparisonCompletedAt),
			fraction: float64(snapshot.Compared) / float64(snapshot.ComparisonTotal), hasProgress: true, priority: 2,
		})
	}
	workerRows, workerProcessing := acquisitionProgressRows(snapshot)
	for _, row := range workerRows {
		add(row)
	}
	if snapshot.AcquisitionWaitingEpisodes > 0 {
		add(updateProgressRow{state: updateRowPending, phase: "Acquire", label: "selected episodes queued", count: fmt.Sprint(snapshot.AcquisitionWaitingEpisodes), priority: 3})
	}
	for _, task := range snapshot.ActiveProcessing {
		if _, renderedInWorkerSlot := workerProcessing[task.ID]; renderedInWorkerSlot {
			continue
		}
		add(updateProgressRow{key: taskProgressKey("process", task), state: updateRowActive, phase: shortProcessingName(task.Operation), label: task.Label, count: "processing", elapsed: time.Since(task.StartedAt), priority: 1})
	}
	if snapshot.ProcessingWaiting > 0 {
		add(updateProgressRow{state: updateRowPending, phase: "Process", label: "operations queued", count: fmt.Sprint(snapshot.ProcessingWaiting), priority: 3})
	}
	if snapshot.CurrentFilePhase == "copy" && snapshot.BatchCopiesTotal > 0 {
		state := updateRowActive
		if snapshot.BatchCopiesCompleted >= snapshot.BatchCopiesTotal {
			state = updateRowComplete
		}
		add(updateProgressRow{
			key:   fmt.Sprintf("copy-batch:%d", snapshot.CurrentBatch),
			state: state, phase: fmt.Sprintf("Batch %d", snapshot.CurrentBatch),
			label:    "device copies, " + formatBytes(snapshot.DeviceBytesCopied),
			count:    fmt.Sprintf("%s/%s, %s", formatCount(snapshot.BatchCopiesCompleted), formatCount(snapshot.BatchCopiesTotal), formatCount(snapshot.CopiesCompleted)),
			rate:     recentRate(snapshot.DeviceBytesPerSecond, snapshot.DeviceRateSampleAt),
			elapsed:  elapsedSince(snapshot.CurrentBatchStartedAt, snapshot.CurrentBatchCompletedAt),
			fraction: float64(snapshot.BatchCopiesCompleted) / float64(snapshot.BatchCopiesTotal), hasProgress: true, priority: 2,
		})
	}
	if snapshot.CurrentFilePhase == "copy" && snapshot.CurrentCopy != "" {
		row := updateProgressRow{
			key:   "copy-file:" + snapshot.CurrentCopy,
			state: updateRowActive, phase: "Copy", label: path.Base(snapshot.CurrentCopy),
			count: formatByteCount(snapshot.CurrentFileBytes, snapshot.CurrentFileTotalBytes),
			rate:  recentRate(snapshot.CurrentFileBytesPerSecond, snapshot.CurrentFileRateSampleAt), elapsed: elapsedSince(snapshot.CurrentFileStartedAt, snapshot.CurrentFileCompletedAt), priority: 1,
		}
		if snapshot.CurrentFileTotalBytes > 0 {
			row.hasProgress = true
			row.fraction = float64(snapshot.CurrentFileBytes) / float64(snapshot.CurrentFileTotalBytes)
		}
		if !snapshot.CurrentFileActive {
			row.state = updateRowComplete
		}
		if snapshot.CurrentFileError != "" {
			row.state = updateRowFatal
			row.count = "failed"
		}
		add(row)
	}
	if snapshot.CurrentFilePhase == "playlist" && snapshot.PlaylistsTotal > 0 && snapshot.PlaylistsWritten < snapshot.PlaylistsTotal {
		state := stateRow(snapshot.PlaylistsWritten >= snapshot.PlaylistsTotal)
		add(updateProgressRow{
			key:   fmt.Sprintf("playlists:%d", snapshot.CurrentBatch),
			state: state, phase: "Playlists", label: snapshot.CurrentPhaseFile("playlist", snapshot.CurrentCopy),
			count:    fmt.Sprintf("%s/%s", formatCount(snapshot.PlaylistsWritten), formatCount(snapshot.PlaylistsTotal)),
			elapsed:  phaseElapsed(snapshot, "playlist"),
			fraction: float64(snapshot.PlaylistsWritten) / float64(snapshot.PlaylistsTotal), hasProgress: true, priority: 2,
		})
	}
	if snapshot.CurrentFilePhase == "delete" && snapshot.DeletesTotal > 0 && snapshot.DeletesCompleted < snapshot.DeletesTotal {
		state := stateRow(snapshot.DeletesCompleted >= snapshot.DeletesTotal)
		add(updateProgressRow{
			key:   fmt.Sprintf("deletes:%d", snapshot.CurrentBatch),
			state: state, phase: "Remove", label: snapshot.CurrentPhaseFile("delete", snapshot.CurrentCopy),
			count:    fmt.Sprintf("%s/%s", formatCount(snapshot.DeletesCompleted), formatCount(snapshot.DeletesTotal)),
			elapsed:  phaseElapsed(snapshot, "delete"),
			fraction: float64(snapshot.DeletesCompleted) / float64(snapshot.DeletesTotal), hasProgress: true, priority: 2,
		})
	}
	if snapshot.ManifestState != "" {
		state := updateRowComplete
		if snapshot.ManifestState == "saving" {
			state = updateRowActive
		} else if snapshot.ManifestState == "failed" {
			state = updateRowFatal
		}
		if state != updateRowComplete {
			add(updateProgressRow{state: state, phase: "Manifest", label: snapshot.ManifestState, elapsed: phaseElapsed(snapshot, "manifest"), priority: 2})
		}
	}
	if snapshot.SignatureState != "" {
		state := updateRowComplete
		if snapshot.SignatureState == "saving" {
			state = updateRowActive
		} else if snapshot.SignatureState == "failed" {
			state = updateRowFatal
		}
		if state != updateRowComplete {
			add(updateProgressRow{state: state, phase: "Signatures", label: snapshot.SignatureState, priority: 2})
		}
	}
	if snapshot.DeviceStateState != "" {
		state := updateRowComplete
		if snapshot.DeviceStateState == "saving" {
			state = updateRowActive
		}
		if state != updateRowComplete {
			add(updateProgressRow{state: state, phase: "Device state", label: snapshot.DeviceStateState, priority: 2})
		}
	}
	if snapshot.VerificationObserved && !snapshot.VerificationComplete {
		state := updateRowActive
		label := snapshot.CurrentVerification
		verifyState := "last"
		if snapshot.VerificationFailedPath != "" {
			state = updateRowFatal
			label = snapshot.VerificationFailedPath
			verifyState = "failed"
		} else if label == "" {
			label = "managed files"
			verifyState = "checking"
		}
		add(updateProgressRow{
			key: "verification", state: state, phase: "Verify", label: label, verification: true, verifyState: verifyState,
			count:    fmt.Sprintf("%s/%s files", formatCount(snapshot.VerificationCompleted), formatCount(snapshot.VerificationTotal)),
			elapsed:  phaseElapsed(snapshot, "verify"),
			fraction: float64(snapshot.VerificationCompleted) / float64(max(snapshot.VerificationTotal, 1)), hasProgress: true, priority: 2,
		})
	}
	if snapshot.TagCacheState != "" {
		state := updateRowComplete
		if snapshot.TagCacheState == "requesting" {
			state = updateRowActive
		} else if snapshot.TagCacheState == "failed" {
			state = updateRowWarning
		}
		if state == updateRowActive || state == updateRowWarning || state == updateRowFatal {
			add(updateProgressRow{state: state, phase: "Rockbox", label: "TagCache " + snapshot.TagCacheState, priority: 2})
		}
	}
	if snapshot.EpisodesSkipped > 0 || snapshot.EpisodesFailed > 0 {
		add(updateProgressRow{
			state: updateRowWarning, phase: "Episodes",
			label: fmt.Sprintf("%d skipped, %d failed", snapshot.EpisodesSkipped, snapshot.EpisodesFailed), priority: 0,
		})
	}
	for _, warning := range takeStrings(snapshot.WarningExamples, 2) {
		label, reason := compactWarningParts(warning)
		add(updateProgressRow{state: updateRowWarning, phase: "Warning", label: label, count: reason, priority: 0})
	}
	return rows
}

func feedProgressRow(task progressTask, state updateRowState, count string) updateProgressRow {
	elapsedTime := time.Since(task.StartedAt)
	priority := 2
	if !task.CompletedAt.IsZero() {
		elapsedTime = task.CompletedAt.Sub(task.StartedAt)
		priority = 3
	}
	if task.Warning {
		state = updateRowWarning
	}
	return updateProgressRow{
		key: taskProgressKey("feed", task), state: state, phase: "Feed",
		label: task.Label, count: count, elapsed: elapsedTime, priority: priority,
	}
}

func taskProgressKey(prefix string, task progressTask) string {
	key := task.ID
	if key == "" {
		key = task.Label
	}
	return prefix + ":" + key
}

func acquisitionProgressRows(snapshot updateProgressSnapshot) ([]updateProgressRow, map[string]struct{}) {
	processingByEpisode := make(map[string]progressTask, len(snapshot.ActiveProcessing))
	for _, task := range snapshot.ActiveProcessing {
		if separator := strings.LastIndex(task.ID, ":"); separator > 0 {
			processingByEpisode[task.ID[:separator]] = task
		}
	}
	tasks := make(map[string]progressTask)
	phase := make(map[string]string)
	renderedProcessing := make(map[string]struct{})
	add := func(task progressTask, kind string) {
		if task.ID == "" {
			task.ID = task.Label
		}
		if kind == "acquire" {
			if processing, exists := processingByEpisode[task.ID]; exists {
				renderedProcessing[processing.ID] = struct{}{}
				processing.ID = task.ID
				processing.Slot = task.Slot
				processing.Label = task.Label
				task = processing
				kind = "processing"
			}
		}
		if existing, exists := phase[task.ID]; exists && acquisitionKindRank(kind) <= acquisitionKindRank(existing) {
			return
		}
		tasks[task.ID] = task
		phase[task.ID] = kind
	}
	for _, task := range snapshot.ActiveAcquisitions {
		add(task, "acquire")
	}
	for _, task := range snapshot.ActiveCacheRetrievals {
		add(task, "cache")
	}
	for _, task := range snapshot.ActiveDownloads {
		add(task, "download")
	}
	for _, task := range snapshot.CompletedAcquisitions {
		add(task, "completed")
	}
	if len(tasks) == 0 {
		return nil, renderedProcessing
	}
	orderedTasks := make([]progressTask, 0, len(tasks))
	for _, task := range tasks {
		orderedTasks = append(orderedTasks, task)
	}
	sort.Slice(orderedTasks, func(i, j int) bool {
		if orderedTasks[i].Slot != orderedTasks[j].Slot {
			return orderedTasks[i].Slot < orderedTasks[j].Slot
		}
		return orderedTasks[i].ID < orderedTasks[j].ID
	})
	bySlot := make(map[int]updateProgressRow, len(tasks))
	maximumSlot := -1
	for _, task := range orderedTasks {
		slot := task.Slot
		for {
			if _, occupied := bySlot[slot]; !occupied {
				break
			}
			slot++
		}
		maximumSlot = max(maximumSlot, slot)
		row := updateProgressRow{
			key: taskProgressKey(phase[task.ID], task), state: updateRowActive,
			phase: "Acquire", label: task.Label, elapsed: time.Since(task.StartedAt), priority: 2,
		}
		switch phase[task.ID] {
		case "download":
			row.phase = "Download"
			row.count = formatByteCount(task.Bytes, task.TotalBytes)
			row.rate = recentRate(task.BytesPerSecond, task.LastSampleAt)
			if task.TotalBytes > 0 {
				row.hasProgress = true
				row.fraction = float64(task.Bytes) / float64(task.TotalBytes)
			}
		case "cache":
			row.phase = "Cache"
			row.count = "retrieving"
		case "processing":
			row.phase = shortProcessingName(task.Operation)
			row.count = "processing"
		case "completed":
			row.count = task.Result
			row.elapsed = elapsedSince(task.StartedAt, task.CompletedAt)
			row.state = updateRowComplete
			row.priority = 3
			if task.Warning {
				row.state = updateRowWarning
			}
			if task.Result == "done" && task.TotalBytes > 0 {
				row.count = formatByteCount(task.TotalBytes, task.TotalBytes)
				row.hasProgress = true
				row.fraction = 1
			}
		default:
			row.count = task.Operation
		}
		bySlot[slot] = row
	}
	slotCount := max(snapshot.AcquisitionSlotCount, maximumSlot+1)
	rows := make([]updateProgressRow, 0, slotCount)
	for slot := 0; slot < slotCount; slot++ {
		if row, exists := bySlot[slot]; exists {
			rows = append(rows, row)
		} else {
			rows = append(rows, updateProgressRow{spacer: true, priority: 3})
		}
	}
	return rows, renderedProcessing
}

func acquisitionKindRank(kind string) int {
	switch kind {
	case "download":
		return 3
	case "cache":
		return 2
	case "processing":
		return 1
	default:
		return 0
	}
}

func (snapshot updateProgressSnapshot) CurrentPhaseFile(phase, relative string) string {
	if snapshot.CurrentFilePhase == phase && relative != "" {
		return relative
	}
	return "changed files"
}
