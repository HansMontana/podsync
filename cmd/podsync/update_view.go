package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func renderUpdateProgress(snapshot updateProgressSnapshot, width, height int, activity string, bar progress.Model, colors, unicode bool) string {
	if width < 1 {
		width = 80
	}
	if height < 1 {
		height = 24
	}
	icon := map[bool]string{true: "✓", false: "[ok]"}[unicode]
	activeIcon := map[bool]string{true: activity, false: "*"}[unicode]
	warningIcon := map[bool]string{true: "⚠", false: "!"}[unicode]
	separator := progressSeparator(unicode)
	device := snapshot.Device
	if device == "" {
		device = "iPod"
	}

	var lines []string
	lines = append(lines, styled("podsync"+separator+"Updating "+device, "cyan", true, colors))
	if snapshot.Finished {
		lines = append(lines, styled(snapshot.Outcome, outcomeColor(snapshot.Outcome), true, colors))
	} else {
		stage := snapshot.Stage
		if stage == "" {
			stage = "Working"
		}
		lines = append(lines, fmt.Sprintf("%s %s%sElapsed %s", activeIcon, stage, separator, elapsed(time.Since(snapshot.StartedAt))))
	}
	var ready []string
	if snapshot.HostConfigReady {
		ready = append(ready, "host config")
	}
	if snapshot.DeviceReady {
		ready = append(ready, "device")
	}
	if snapshot.DeviceConfigReady {
		ready = append(ready, "device config")
	}
	if snapshot.PlaybackReady {
		ready = append(ready, "Rockbox state")
	}
	if len(ready) > 0 {
		lines = append(lines, icon+" Ready: "+strings.Join(ready, separator))
	}
	if snapshot.FeedTotal > 0 {
		prefix := fmt.Sprintf("Feeds: %d/%d", snapshot.FeedsCompleted, snapshot.FeedTotal)
		lines = append(lines, withBar(prefix, snapshot.FeedsCompleted, snapshot.FeedTotal, width, bar, colors))
		if len(snapshot.ActiveFeeds) > 0 {
			feedNames := make([]string, 0, len(snapshot.ActiveFeeds))
			for _, task := range takeTasks(snapshot.ActiveFeeds, 2) {
				feedNames = append(feedNames, task.Label)
			}
			more := len(snapshot.ActiveFeeds) - len(feedNames)
			if more > 0 {
				feedNames = append(feedNames, fmt.Sprintf("+%d", more))
			}
			lines = append(lines, fmt.Sprintf("%s Fetching: %s", activeIcon, strings.Join(feedNames, ", ")))
		}
	}
	if snapshot.FeedApplyComplete {
		feedLine := fmt.Sprintf("%s Feed results: %d succeeded%s%d failed", icon, snapshot.FeedsSucceeded, separator, snapshot.FeedFailures)
		if snapshot.CatalogSaveState != "" {
			feedLine += separator + "catalog " + snapshot.CatalogSaveState
		}
		lines = append(lines, feedLine)
	}
	if snapshot.ComparisonTotal > 0 {
		prefix := fmt.Sprintf("Episodes: %d selected%scomparison %d/%d", snapshot.Selected, separator, snapshot.Compared, snapshot.ComparisonTotal)
		lines = append(lines, withBar(prefix, snapshot.Compared, snapshot.ComparisonTotal, width, bar, colors))
	} else if snapshot.Selected > 0 {
		lines = append(lines, fmt.Sprintf("%s Episodes selected: %d", icon, snapshot.Selected))
	}
	if snapshot.ComparisonComplete {
		preflight := fmt.Sprintf("Preflight: device %d | repair %d | cache %d | download %d", snapshot.Plan.OnDevice, snapshot.Plan.RepairExisting, snapshot.Plan.CacheCandidates+snapshot.LateCacheCandidates, snapshot.Plan.DownloadsNeeded+snapshot.LateDownloads)
		lines = append(lines, preflight)
		if snapshot.Plan.CacheCandidates+snapshot.LateCacheCandidates+snapshot.Plan.DownloadsNeeded+snapshot.LateDownloads == 0 {
			lines = append(lines, icon+" No media retrieval required")
		}
	}
	if snapshot.CacheRetrieved > 0 || snapshot.NetworkDownloaded > 0 || snapshot.SharedMediaReuse > 0 {
		lines = append(lines, fmt.Sprintf("Retrieved: cache %d | network %d | shared episode reuse %d", snapshot.CacheRetrieved, snapshot.NetworkDownloaded, snapshot.SharedMediaReuse))
	}
	activeRetrievals := make([]progressTask, 0, len(snapshot.ActiveDownloads)+len(snapshot.ActiveCacheRetrievals))
	activeRetrievals = append(activeRetrievals, snapshot.ActiveDownloads...)
	activeRetrievals = append(activeRetrievals, snapshot.ActiveCacheRetrievals...)
	if len(activeRetrievals) == 0 {
		activeRetrievals = append(activeRetrievals, snapshot.ActiveAcquisitions...)
	}
	if len(activeRetrievals) > 0 {
		lines = append(lines, fmt.Sprintf("%s Acquiring media: %d active", activeIcon, len(activeRetrievals)))
		for _, task := range takeTasks(activeRetrievals, 2) {
			lines = append(lines, fmt.Sprintf("  %s %s%s%s", task.Operation, task.Label, separator, elapsed(time.Since(task.StartedAt))))
		}
		if len(activeRetrievals) > 2 {
			lines = append(lines, fmt.Sprintf("  +%d more acquisition tasks", len(activeRetrievals)-2))
		}
	}
	if snapshot.AcquisitionWaitingEpisodes > 0 {
		lines = append(lines, fmt.Sprintf("  %d selected episodes queued", snapshot.AcquisitionWaitingEpisodes))
	}
	for _, task := range takeTasks(snapshot.ActiveProcessing, 1) {
		lines = append(lines, fmt.Sprintf("%s Processing %s: %s%s%s", activeIcon, task.Operation, task.Label, separator, elapsed(time.Since(task.StartedAt))))
	}
	if snapshot.ProcessingWaiting > 0 {
		lines = append(lines, fmt.Sprintf("  %d processing operations waiting", snapshot.ProcessingWaiting))
	}
	if snapshot.ProcessingEpisodesComplete > 0 || snapshot.ProcessingOperationsDone > 0 || snapshot.ProcessingOperationsFailed > 0 {
		lines = append(lines, fmt.Sprintf("Processed: %d episodes | %d operations complete | %d failed", snapshot.ProcessingEpisodesComplete, snapshot.ProcessingOperationsDone, snapshot.ProcessingOperationsFailed))
	}
	readyFromMedia := snapshot.ReadyCache + snapshot.ReadyNetwork
	if readyFromMedia > 0 {
		lines = append(lines, fmt.Sprintf("Ready: cache %d | network %d", snapshot.ReadyCache, snapshot.ReadyNetwork))
	}
	if snapshot.ReadyOnDevice > 0 || snapshot.ReadyRepaired > 0 {
		lines = append(lines, fmt.Sprintf("Reused on device: %d | repaired: %d", snapshot.ReadyOnDevice, snapshot.ReadyRepaired))
	}
	if snapshot.CopiesTotal > 0 || snapshot.CopiesCompleted > 0 {
		if snapshot.BatchCopiesTotal > 0 {
			prefix := fmt.Sprintf("Transfer batch %s: %d/%d | %d files complete | %s", batchLabel(snapshot.CurrentBatch), snapshot.BatchCopiesCompleted, snapshot.BatchCopiesTotal, snapshot.CopiesCompleted, elapsed(time.Since(snapshot.CurrentBatchStartedAt)))
			lines = append(lines, withBar(prefix, snapshot.BatchCopiesCompleted, snapshot.BatchCopiesTotal, width, bar, colors))
		} else {
			lines = append(lines, fmt.Sprintf("%s Transferring files to iPod | %d complete", activeIcon, snapshot.CopiesCompleted))
		}
	}
	if snapshot.PlaylistsTotal > 0 || snapshot.DeletesTotal > 0 {
		lines = append(lines, fmt.Sprintf("Playlists: %d/%d | files removed: %d/%d", snapshot.PlaylistsWritten, snapshot.PlaylistsTotal, snapshot.DeletesCompleted, snapshot.DeletesTotal))
	}
	if snapshot.TagCacheState != "" {
		line := "Rockbox TagCache: " + snapshot.TagCacheState
		if snapshot.VerifiedFiles > 0 {
			line += fmt.Sprintf(" | verified %d files", snapshot.VerifiedFiles)
		}
		lines = append(lines, line)
	}
	if snapshot.VerifiedFiles > 0 && snapshot.TagCacheState == "" {
		lines = append(lines, fmt.Sprintf("%s Device verified: %d managed files", icon, snapshot.VerifiedFiles))
	}
	if snapshot.EpisodesSkipped > 0 || snapshot.EpisodesFailed > 0 {
		lines = append(lines, styled(fmt.Sprintf("%s Episodes: %d skipped | %d failed", warningIcon, snapshot.EpisodesSkipped, snapshot.EpisodesFailed), "yellow", false, colors))
	}
	if snapshot.Warnings > 0 {
		lines = append(lines, styled(fmt.Sprintf("%s %d warnings; details are in the log", warningIcon, snapshot.Warnings), "yellow", false, colors))
		for _, example := range takeStrings(snapshot.WarningExamples, 1) {
			lines = append(lines, "  "+example)
		}
	}
	if snapshot.Finished {
		lines = append(lines, fmt.Sprintf("Duration: %s", snapshot.Duration.Round(time.Second)))
		if snapshot.LogPath != "" {
			logPath := abbreviateHome(snapshot.LogPath)
			lines = append(lines, strings.Split(ansi.Wrap("Log: "+logPath, width, "/_-"), "\n")...)
		}
		if snapshot.FinalError != "" {
			lines = append(lines, "Error: "+snapshot.FinalError)
		}
	}

	lines = fitProgressHeight(lines, width, height, snapshot.Finished, snapshot, activeIcon, warningIcon, colors, unicode)
	for index := range lines {
		lines[index] = ansi.Truncate(lines[index], width, "...")
	}
	return strings.Join(lines, "\n")
}

func withBar(label string, completed, total, terminalWidth int, bar progress.Model, colors bool) string {
	if total <= 0 {
		return label
	}
	barWidth := max(6, min(24, terminalWidth/5))
	bar.SetWidth(barWidth)
	if colors {
		bar.FullColor = lipgloss.Color("2")
		bar.EmptyColor = lipgloss.Color("8")
	} else {
		bar.FullColor = lipgloss.NoColor{}
		bar.EmptyColor = lipgloss.NoColor{}
	}
	percentage := float64(completed) / float64(total)
	return label + "  " + bar.ViewAs(percentage)
}

func styled(value, color string, bold, enabled bool) string {
	if !enabled {
		return value
	}
	palette := map[string]string{"cyan": "6", "green": "2", "yellow": "3", "red": "1"}
	style := lipgloss.NewStyle().Foreground(lipgloss.Color(palette[color]))
	if bold {
		style = style.Bold(true)
	}
	return style.Render(value)
}

func outcomeColor(outcome string) string {
	if strings.Contains(outcome, "failed") {
		return "red"
	}
	if strings.Contains(outcome, "warning") {
		return "yellow"
	}
	return "green"
}

func elapsed(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	return duration.Round(time.Second).String()
}

func batchLabel(batch int) string {
	if batch == 0 {
		return "final"
	}
	return fmt.Sprint(batch)
}

func takeTasks(tasks []progressTask, limit int) []progressTask {
	if len(tasks) <= limit {
		return tasks
	}
	return tasks[:limit]
}

func takeStrings(values []string, limit int) []string {
	if len(values) <= limit {
		return values
	}
	return values[:limit]
}

func fitProgressHeight(lines []string, width, height int, finished bool, snapshot updateProgressSnapshot, activeIcon, warningIcon string, colors, unicode bool) []string {
	if height < 1 || len(lines) <= height {
		return lines
	}
	if finished {
		return compactFinalProgress(snapshot, width, height, colors, unicode)
	}
	if height < 10 {
		compact := []string{
			styled("podsync"+progressSeparator(unicode)+"Updating "+snapshot.Device, "cyan", true, colors),
		}
		compact = append(compact, activeIcon+" "+snapshot.Stage)
		if snapshot.FeedTotal > 0 {
			compact = append(compact, fmt.Sprintf("Feeds: %d/%d%s%d failed", snapshot.FeedsCompleted, snapshot.FeedTotal, progressSeparator(unicode), snapshot.FeedFailures))
		}
		if snapshot.Selected > 0 {
			compact = append(compact, fmt.Sprintf("Episodes: %d selected%s%d compared", snapshot.Selected, progressSeparator(unicode), snapshot.Compared))
		}
		compact = append(compact, fmt.Sprintf("Media: cache %d%sdownloaded %d%sshared %d", snapshot.CacheRetrieved, progressSeparator(unicode), snapshot.NetworkDownloaded, progressSeparator(unicode), snapshot.SharedMediaReuse))
		compact = append(compact, fmt.Sprintf("Ready: cache %d%snetwork %d%sdevice %d", snapshot.ReadyCache, progressSeparator(unicode), snapshot.ReadyNetwork, progressSeparator(unicode), snapshot.ReadyOnDevice))
		if snapshot.BatchCopiesTotal > 0 {
			compact = append(compact, fmt.Sprintf("Transfer: %d/%d%s%d total", snapshot.BatchCopiesCompleted, snapshot.BatchCopiesTotal, progressSeparator(unicode), snapshot.CopiesCompleted))
		}
		if snapshot.Warnings > 0 {
			compact = append(compact, styled(fmt.Sprintf("%s %d warnings", warningIcon, snapshot.Warnings), "yellow", false, colors))
		}
		if len(compact) > height {
			compact = compact[:height]
		}
		return compact
	}

	limited := append([]string(nil), lines[:height-1]...)
	limited = append(limited, "...")
	return limited
}

func compactFinalProgress(snapshot updateProgressSnapshot, width, height int, colors, unicode bool) []string {
	if width < 1 {
		width = 80
	}
	mandatory := []string{
		styled("podsync"+progressSeparator(unicode)+"Updating "+snapshot.Device, "cyan", true, colors),
		styled(snapshot.Outcome, outcomeColor(snapshot.Outcome), true, colors),
		"Duration: " + elapsed(snapshot.Duration),
	}
	var details []string
	if snapshot.FeedTotal > 0 {
		details = append(details, fmt.Sprintf("Feeds: %d/%d succeeded%s%d failed", snapshot.FeedsSucceeded, snapshot.FeedTotal, progressSeparator(unicode), snapshot.FeedFailures))
	}
	if snapshot.Selected > 0 {
		details = append(details, fmt.Sprintf("Episodes: %d selected%s%d compared", snapshot.Selected, progressSeparator(unicode), snapshot.Compared))
	}
	if snapshot.ComparisonComplete {
		details = append(details, fmt.Sprintf("Preflight: device %d%scache %d%sdownload %d", snapshot.Plan.OnDevice, progressSeparator(unicode), snapshot.Plan.CacheCandidates+snapshot.LateCacheCandidates, progressSeparator(unicode), snapshot.Plan.DownloadsNeeded+snapshot.LateDownloads))
	}
	if snapshot.CacheRetrieved > 0 || snapshot.NetworkDownloaded > 0 || snapshot.SharedMediaReuse > 0 {
		details = append(details, fmt.Sprintf("Retrieved: cache %d%snetwork %d%sshared %d", snapshot.CacheRetrieved, progressSeparator(unicode), snapshot.NetworkDownloaded, progressSeparator(unicode), snapshot.SharedMediaReuse))
	}
	if snapshot.ReadyCache > 0 || snapshot.ReadyNetwork > 0 || snapshot.ReadyOnDevice > 0 || snapshot.ReadyRepaired > 0 {
		details = append(details, fmt.Sprintf("Ready: cache %d%snetwork %d%sdevice %d%srepaired %d", snapshot.ReadyCache, progressSeparator(unicode), snapshot.ReadyNetwork, progressSeparator(unicode), snapshot.ReadyOnDevice, progressSeparator(unicode), snapshot.ReadyRepaired))
	}
	processingSummary := ""
	if snapshot.ProcessingEpisodesComplete > 0 || snapshot.ProcessingOperationsDone > 0 || snapshot.ProcessingOperationsFailed > 0 {
		processingSummary = fmt.Sprintf("Processing: %d episodes%s%d ops%s%d failed", snapshot.ProcessingEpisodesComplete, progressSeparator(unicode), snapshot.ProcessingOperationsDone, progressSeparator(unicode), snapshot.ProcessingOperationsFailed)
		details = append(details, processingSummary)
	}
	filesSummary := ""
	if snapshot.CopiesCompleted > 0 || snapshot.PlaylistsWritten > 0 || snapshot.DeletesCompleted > 0 {
		filesSummary = fmt.Sprintf("Files: %d copied%s%d playlists%s%d deleted", snapshot.CopiesCompleted, progressSeparator(unicode), snapshot.PlaylistsWritten, progressSeparator(unicode), snapshot.DeletesCompleted)
		details = append(details, filesSummary)
	}
	if snapshot.TagCacheState != "" {
		details = append(details, "Rockbox TagCache: "+snapshot.TagCacheState)
	}
	warningSummary := ""
	if snapshot.Warnings > 0 {
		warningSummary = styled(fmt.Sprintf("Warnings: %d%sdetails in log", snapshot.Warnings, progressSeparator(unicode)), "yellow", false, colors)
		details = append(details, warningSummary)
	}
	errorSummary := ""
	if snapshot.FinalError != "" {
		errorSummary = "Error: " + snapshot.FinalError
		details = append(details, errorSummary)
	}
	var logLines []string
	if snapshot.LogPath != "" {
		logLines = strings.Split(ansi.Wrap("Log: "+abbreviateHome(snapshot.LogPath), width, "/_-"), "\n")
	}
	lines := append([]string(nil), mandatory...)
	availableDetails := height - len(mandatory) - len(logLines)
	if availableDetails < 0 {
		availableDetails = 0
	}
	if len(details) > availableDetails {
		// Keep processing counts, completed files, and failure details on short terminals.
		details = prioritizeFinalDetails(details, []string{errorSummary, warningSummary, processingSummary, filesSummary}, availableDetails)
	}
	lines = append(lines, details...)
	lines = append(lines, logLines...)
	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}

func prioritizeFinalDetails(details, preferred []string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	if len(details) <= limit {
		return details
	}
	selected := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	appendDetail := func(detail string) {
		if detail == "" || len(selected) == limit {
			return
		}
		if _, exists := seen[detail]; exists {
			return
		}
		selected = append(selected, detail)
		seen[detail] = struct{}{}
	}
	for _, detail := range preferred {
		appendDetail(detail)
	}
	for _, detail := range details {
		appendDetail(detail)
	}
	return selected
}

func terminalUsesUTF8() bool {
	for _, variable := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		value := strings.ToUpper(os.Getenv(variable))
		if value != "" {
			return strings.Contains(value, "UTF-8") || strings.Contains(value, "UTF8")
		}
	}
	return false
}

func progressSeparator(unicode bool) string {
	if unicode {
		return " · "
	}
	return " | "
}

func abbreviateHome(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	relative, err := filepath.Rel(home, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.Join("~", relative)
}
