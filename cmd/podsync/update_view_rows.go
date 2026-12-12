package main

import (
	"fmt"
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
	key         string
	state       updateRowState
	phase       string
	label       string
	count       string
	rate        string
	elapsed     time.Duration
	fraction    float64
	hasProgress bool
	priority    int
	order       int
}

func renderUpdateProgress(snapshot updateProgressSnapshot, width, height int, activity string, bar progress.Model, colors, unicode bool) string {
	return renderUpdateProgressWithBars(snapshot, width, height, activity, bar, nil, colors, unicode)
}

func renderUpdateProgressWithBars(snapshot updateProgressSnapshot, width, height int, activity string, bar progress.Model, bars map[string]progress.Model, colors, unicode bool) string {
	if width < 1 {
		width = 80
	}
	if height < 1 {
		height = 24
	}
	separator := progressSeparator(unicode)
	if snapshot.Finished {
		return joinProgressLines([]string{"Final update summary follows"}, width, height, unicode)
	}
	device := snapshot.Device
	if device == "" {
		device = "iPod"
	}
	header := styled("podsync"+separator+"Updating "+device, "cyan", true, colors)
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
	lines = append(lines, fmt.Sprintf("%s %s  %s", activity, stage, elapsed(time.Since(stageStarted))))
	rows := fitUpdateRows(updateProgressRows(snapshot), height-len(lines))
	lines = append(lines, renderUpdateRows(rows, width, activity, bar, bars, colors, unicode)...)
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

	if snapshot.HostConfigReady && !snapshot.DeviceReady {
		add(updateProgressRow{state: updateRowComplete, phase: "Host config", label: "loaded", priority: 3})
	}
	if !snapshot.DeviceReady {
		add(updateProgressRow{state: updateRowActive, phase: "Discover", label: "mounted device", priority: 2})
	} else if !snapshot.DeviceConfigReady {
		add(updateProgressRow{state: updateRowActive, phase: "Device config", label: "loading", priority: 2})
	} else if !snapshot.PlaybackReady && snapshot.Selected == 0 {
		add(updateProgressRow{state: updateRowActive, phase: "Rockbox", label: "loading playback state", priority: 2})
	}

	if snapshot.FeedTotal > 0 {
		state := updateRowActive
		if snapshot.FeedsCompleted >= snapshot.FeedTotal {
			state = updateRowComplete
			if snapshot.FeedFailures > 0 {
				state = updateRowWarning
			}
		}
		elapsedTime := time.Duration(0)
		if !snapshot.FeedFetchStartedAt.IsZero() {
			elapsedTime = time.Since(snapshot.FeedFetchStartedAt)
		}
		add(updateProgressRow{
			key:   "feed-fetch",
			state: state, phase: "Fetch feeds", label: "source requests",
			count:   fmt.Sprintf("%s/%s", formatCount(snapshot.FeedsCompleted), formatCount(snapshot.FeedTotal)),
			elapsed: elapsedTime, fraction: float64(snapshot.FeedsCompleted) / float64(snapshot.FeedTotal),
			hasProgress: true, priority: 2,
		})
		for _, task := range snapshot.ActiveFeeds {
			add(updateProgressRow{key: taskProgressKey("feed", task), state: updateRowActive, phase: "Feed", label: task.Label, count: "fetching", elapsed: time.Since(task.StartedAt), priority: 2})
		}
		if snapshot.FeedsCompleted >= snapshot.FeedTotal {
			applyState := stateRow(snapshot.FeedApplyComplete)
			add(updateProgressRow{state: applyState, phase: "Apply feeds", label: "fetched results", priority: 2})
		}
		if snapshot.CatalogSaveState != "" {
			saveState := updateRowActive
			if snapshot.CatalogSaveState == "saved" || snapshot.CatalogSaveState == "unchanged" {
				saveState = updateRowComplete
			}
			add(updateProgressRow{state: saveState, phase: "Save catalog", label: snapshot.CatalogSaveState, priority: 2})
		}
		if snapshot.RefreshReportReady {
			resultState := updateRowComplete
			if snapshot.FeedFailures > 0 {
				resultState = updateRowWarning
			}
			add(updateProgressRow{
				state: resultState, phase: "Refresh result",
				label: fmt.Sprintf("%s succeeded · %s failed", formatCount(snapshot.FeedsSucceeded), formatCount(snapshot.FeedFailures)), priority: 3,
			})
		}
	}

	if snapshot.ComparisonTotal > 0 {
		state := stateRow(snapshot.ComparisonComplete)
		label := snapshot.CurrentComparison
		if snapshot.ComparisonComplete {
			label = "selected episodes"
		}
		if label == "" {
			label = "selected episodes"
		}
		if snapshot.CurrentComparisonOperation != "" && !snapshot.ComparisonComplete {
			label = snapshot.CurrentComparisonOperation + ": " + label
		}
		add(updateProgressRow{
			key:   "comparison",
			state: state, phase: "Compare", label: label,
			count:    fmt.Sprintf("%s/%s", formatCount(snapshot.Compared), formatCount(snapshot.ComparisonTotal)),
			elapsed:  time.Since(snapshot.ComparisonStartedAt),
			fraction: float64(snapshot.Compared) / float64(snapshot.ComparisonTotal), hasProgress: true, priority: 2,
		})
	}
	if snapshot.ComparisonComplete {
		add(updateProgressRow{
			state: updateRowComplete, phase: "Preflight",
			label: fmt.Sprintf("device %s · repair %s", formatCount(snapshot.Plan.OnDevice), formatCount(snapshot.Plan.RepairExisting)), priority: 3,
		})
		add(updateProgressRow{
			state: updateRowComplete, phase: "Candidates",
			label: fmt.Sprintf("cache %s · downloads %s", formatCount(snapshot.Plan.CacheCandidates+snapshot.LateCacheCandidates), formatCount(snapshot.Plan.DownloadsNeeded+snapshot.LateDownloads)), priority: 3,
		})
	}
	if snapshot.CacheRetrieved > 0 || snapshot.CacheRetrievalFailures > 0 || snapshot.NetworkDownloaded > 0 || snapshot.NetworkDownloadFailures > 0 || snapshot.SharedMediaReuse > 0 || snapshot.NetworkBytesReceived > 0 {
		add(updateProgressRow{
			state: updateRowComplete, phase: "Retrieved",
			label: fmt.Sprintf("cache %s · network %s · shared episodes %s",
				formatCount(snapshot.CacheRetrieved), formatCount(snapshot.NetworkDownloaded), formatCount(snapshot.SharedMediaReuse)),
			count: fmt.Sprintf("%s received", formatBytes(snapshot.NetworkBytesReceived)),
			rate:  recentRate(snapshot.NetworkBytesPerSecond, snapshot.NetworkRateSampleAt), priority: 3,
		})
	}
	for _, task := range snapshot.ActiveDownloads {
		row := updateProgressRow{
			key:   taskProgressKey("download", task),
			state: updateRowActive, phase: "Download", label: task.Label,
			count: formatByteCount(task.Bytes, task.TotalBytes), rate: recentRate(task.BytesPerSecond, task.LastSampleAt),
			elapsed: time.Since(task.StartedAt), priority: 2,
		}
		if task.TotalBytes > 0 {
			row.hasProgress = true
			row.fraction = float64(task.Bytes) / float64(task.TotalBytes)
		}
		add(row)
	}
	for _, task := range snapshot.ActiveCacheRetrievals {
		add(updateProgressRow{key: taskProgressKey("cache", task), state: updateRowActive, phase: "Cache", label: task.Label, count: "retrieving", elapsed: time.Since(task.StartedAt), priority: 2})
	}
	if len(snapshot.ActiveDownloads)+len(snapshot.ActiveCacheRetrievals) == 0 {
		for _, task := range snapshot.ActiveAcquisitions {
			add(updateProgressRow{key: taskProgressKey("acquire", task), state: updateRowActive, phase: "Acquire", label: task.Label, count: task.Operation, elapsed: time.Since(task.StartedAt), priority: 2})
		}
	}
	if snapshot.AcquisitionWaitingEpisodes > 0 {
		add(updateProgressRow{state: updateRowPending, phase: "Acquire", label: "selected episodes queued", count: fmt.Sprint(snapshot.AcquisitionWaitingEpisodes), priority: 3})
	}
	for _, task := range snapshot.ActiveProcessing {
		add(updateProgressRow{key: taskProgressKey("process", task), state: updateRowActive, phase: shortProcessingName(task.Operation), label: task.Label, count: "processing", elapsed: time.Since(task.StartedAt), priority: 1})
	}
	if snapshot.ProcessingWaiting > 0 {
		add(updateProgressRow{state: updateRowPending, phase: "Process", label: "operations queued", count: fmt.Sprint(snapshot.ProcessingWaiting), priority: 3})
	}
	if snapshot.ProcessingEpisodesComplete > 0 || snapshot.ProcessingOperationsDone > 0 || snapshot.ProcessingOperationsFailed > 0 {
		state := updateRowComplete
		if snapshot.ProcessingOperationsFailed > 0 {
			state = updateRowWarning
		}
		add(updateProgressRow{
			state: state, phase: "Processed",
			label: fmt.Sprintf("%s episodes · %s operations · %s failed", formatCount(snapshot.ProcessingEpisodesComplete), formatCount(snapshot.ProcessingOperationsDone), formatCount(snapshot.ProcessingOperationsFailed)), priority: 3,
		})
	}
	prepared := snapshot.ReadyOnDevice + snapshot.ReadyRepaired + snapshot.ReadyCache + snapshot.ReadyNetwork
	if prepared > 0 {
		add(updateProgressRow{
			state: updateRowComplete, phase: "Prepared",
			label: fmt.Sprintf("device %s · repairs %s · cache %s · network/shared %s",
				formatCount(snapshot.ReadyOnDevice), formatCount(snapshot.ReadyRepaired), formatCount(snapshot.ReadyCache), formatCount(snapshot.ReadyNetwork)),
			count: fmt.Sprintf("%s episodes", formatCount(prepared)), priority: 3,
		})
	}
	if snapshot.CurrentFilePhase == "copy" && snapshot.BatchCopiesTotal > 0 {
		add(updateProgressRow{
			key:   fmt.Sprintf("copy-batch:%d", snapshot.CurrentBatch),
			state: updateRowActive, phase: fmt.Sprintf("Batch %d", snapshot.CurrentBatch),
			label:    "device copies · " + formatBytes(snapshot.DeviceBytesCopied),
			count:    fmt.Sprintf("%s/%s · %s", formatCount(snapshot.BatchCopiesCompleted), formatCount(snapshot.BatchCopiesTotal), formatCount(snapshot.CopiesCompleted)),
			rate:     recentRate(snapshot.DeviceBytesPerSecond, snapshot.DeviceRateSampleAt),
			elapsed:  time.Since(snapshot.CurrentBatchStartedAt),
			fraction: float64(snapshot.BatchCopiesCompleted) / float64(snapshot.BatchCopiesTotal), hasProgress: true, priority: 2,
		})
	} else if snapshot.CopiesTotal > 0 || snapshot.CopiesCompleted > 0 {
		add(updateProgressRow{
			state: updateRowComplete, phase: "Transfer",
			label: "files copied · " + formatBytes(snapshot.DeviceBytesCopied), count: formatCount(snapshot.CopiesCompleted),
			rate: recentRate(snapshot.DeviceBytesPerSecond, snapshot.DeviceRateSampleAt), priority: 3,
		})
	}
	if snapshot.CurrentFilePhase == "copy" && snapshot.CurrentCopy != "" {
		row := updateProgressRow{
			key:   "copy-file:" + snapshot.CurrentCopy,
			state: updateRowActive, phase: "Copy", label: snapshot.CurrentCopy,
			count: formatByteCount(snapshot.CurrentFileBytes, snapshot.CurrentFileTotalBytes),
			rate:  recentRate(snapshot.CurrentFileBytesPerSecond, snapshot.CurrentFileRateSampleAt), elapsed: time.Since(snapshot.CurrentFileStartedAt), priority: 1,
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
	if snapshot.PlaylistsTotal > 0 {
		state := stateRow(snapshot.PlaylistsWritten >= snapshot.PlaylistsTotal)
		add(updateProgressRow{
			key:   fmt.Sprintf("playlists:%d", snapshot.CurrentBatch),
			state: state, phase: "Playlists", label: snapshot.CurrentPhaseFile("playlist", snapshot.CurrentCopy),
			count:    fmt.Sprintf("%s/%s", formatCount(snapshot.PlaylistsWritten), formatCount(snapshot.PlaylistsTotal)),
			elapsed:  phaseElapsed(snapshot, "playlist"),
			fraction: float64(snapshot.PlaylistsWritten) / float64(snapshot.PlaylistsTotal), hasProgress: true, priority: 2,
		})
	}
	if snapshot.DeletesTotal > 0 {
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
		add(updateProgressRow{state: state, phase: "Manifest", label: snapshot.ManifestState, elapsed: phaseElapsed(snapshot, "manifest"), priority: 2})
	}
	if snapshot.SignatureState != "" {
		state := updateRowComplete
		if snapshot.SignatureState == "saving" {
			state = updateRowActive
		} else if snapshot.SignatureState == "failed" {
			state = updateRowFatal
		}
		add(updateProgressRow{state: state, phase: "Signatures", label: snapshot.SignatureState, priority: 2})
	}
	if snapshot.DeviceStateState != "" {
		state := updateRowComplete
		if snapshot.DeviceStateState == "saving" {
			state = updateRowActive
		}
		add(updateProgressRow{state: state, phase: "Device state", label: snapshot.DeviceStateState, priority: 2})
	}
	if snapshot.VerificationTotal > 0 {
		state := stateRow(snapshot.VerificationCompleted >= snapshot.VerificationTotal)
		add(updateProgressRow{
			key:   "verification",
			state: state, phase: "Verify", label: snapshot.CurrentVerification,
			count:    fmt.Sprintf("%s/%s", formatCount(snapshot.VerificationCompleted), formatCount(snapshot.VerificationTotal)),
			elapsed:  phaseElapsed(snapshot, "verify"),
			fraction: float64(snapshot.VerificationCompleted) / float64(snapshot.VerificationTotal), hasProgress: true, priority: 2,
		})
	} else if snapshot.VerificationComplete {
		add(updateProgressRow{state: updateRowComplete, phase: "Verify", label: "no managed files", count: "0", priority: 2})
	}
	if snapshot.TagCacheState != "" {
		state := updateRowComplete
		if snapshot.TagCacheState == "requesting" {
			state = updateRowActive
		} else if snapshot.TagCacheState == "failed" {
			state = updateRowWarning
		}
		add(updateProgressRow{state: state, phase: "Rockbox", label: "TagCache " + snapshot.TagCacheState, priority: 2})
	}
	if snapshot.EpisodesSkipped > 0 || snapshot.EpisodesFailed > 0 {
		add(updateProgressRow{
			state: updateRowWarning, phase: "Episodes",
			label: fmt.Sprintf("%d skipped · %d failed", snapshot.EpisodesSkipped, snapshot.EpisodesFailed), priority: 0,
		})
	}
	for _, warning := range takeStrings(snapshot.WarningExamples, 2) {
		label, reason := compactWarningParts(warning)
		add(updateProgressRow{state: updateRowWarning, phase: "Warning", label: label, count: reason, priority: 0})
	}
	return rows
}

func taskProgressKey(prefix string, task progressTask) string {
	key := task.ID
	if key == "" {
		key = task.Label
	}
	return prefix + ":" + key
}

func (snapshot updateProgressSnapshot) CurrentPhaseFile(phase, relative string) string {
	if snapshot.CurrentFilePhase == phase && relative != "" {
		return relative
	}
	return "changed files"
}
