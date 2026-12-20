package main

import (
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func fitUpdateRows(rows []updateProgressRow, available int) []updateProgressRow {
	if available <= 0 {
		return nil
	}
	if len(rows) <= available {
		return rows
	}
	ordered := append([]updateProgressRow(nil), rows...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].priority == ordered[j].priority {
			return ordered[i].order < ordered[j].order
		}
		return ordered[i].priority < ordered[j].priority
	})
	keepCount := available
	hiddenActive := countActiveRows(ordered[keepCount:])
	if hiddenActive > 0 && available > 1 {
		keepCount--
		hiddenActive = countActiveRows(ordered[keepCount:])
	}
	keep := ordered[:keepCount]
	selected := make(map[int]struct{}, len(keep))
	for _, row := range keep {
		selected[row.order] = struct{}{}
	}
	visible := make([]updateProgressRow, 0, available)
	for _, row := range rows {
		if _, ok := selected[row.order]; ok {
			visible = append(visible, row)
		}
	}
	if hiddenActive > 0 && available > len(keep) {
		visible = append(visible, moreProgressRow(hiddenActive))
	}
	return visible
}

func countActiveRows(rows []updateProgressRow) int {
	active := 0
	for _, row := range rows {
		if row.state == updateRowActive {
			active++
		}
	}
	return active
}

func moreProgressRow(active int) updateProgressRow {
	return updateProgressRow{state: updateRowWarning, phase: "More", label: "active operations hidden", count: fmt.Sprintf("+%d", active), priority: 0}
}

func phaseElapsed(snapshot updateProgressSnapshot, phase string) time.Duration {
	if snapshot.CurrentFilePhase != phase || snapshot.CurrentPhaseStartedAt.IsZero() {
		return 0
	}
	return elapsedSince(snapshot.CurrentPhaseStartedAt, snapshot.CurrentPhaseCompletedAt)
}

type progressColumns struct {
	phase   int
	label   int
	bar     int
	count   int
	rate    int
	elapsed int
}

func renderUpdateRows(rows []updateProgressRow, width int, activity string, bar progress.Model, colors, unicode bool) []string {
	columns := progressColumnsForWidth(width)
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, renderUpdateRow(row, columns, width, activity, bar, colors, unicode))
	}
	return lines
}

func progressColumnsForWidth(width int) progressColumns {
	columns := progressColumns{phase: 12, count: 14, elapsed: 7}
	if width < 112 {
		columns.phase = 9
		columns.count = 11
		columns.elapsed = 6
	}
	if width < 65 {
		columns.phase = 6
		columns.count = 12
		columns.elapsed = 5
	}
	if width >= 112 {
		columns.rate = 12
	} else if width >= 80 {
		columns.rate = 10
	}
	separators := 5
	if columns.rate > 0 {
		separators++
	}
	remaining := max(0, width-2-columns.phase-columns.count-columns.rate-columns.elapsed-separators)
	minimumBar := min(8, remaining)
	maxLabel := width / 3
	if width >= 112 {
		maxLabel = 40
	} else if width >= 80 {
		maxLabel = width/4 + 5
	} else if width >= 65 {
		maxLabel = 26
	}
	columns.label = min(maxLabel, max(0, remaining-minimumBar))
	columns.bar = max(0, remaining-columns.label)
	return columns
}

func renderUpdateRow(row updateProgressRow, columns progressColumns, width int, activity string, bar progress.Model, colors, unicode bool) string {
	if row.spacer {
		return ""
	}
	if row.verification {
		return renderVerificationProgressRow(row, width, activity, bar, colors, unicode)
	}
	stateColor := updateRowColor(row.state)
	status := updateRowGlyph(row.state, activity, unicode)
	phase := fitProgressPhase(row.phase, columns.phase, unicode)
	label := truncateProgressText(row.label, columns.label, unicode)
	parts := []string{
		padProgressText(status, 2),
		padProgressText(styled(phase, stateColor, row.state == updateRowActive, colors), columns.phase),
		padProgressText(label, columns.label),
	}
	if columns.bar > 0 {
		barText := strings.Repeat(" ", columns.bar)
		if row.hasProgress {
			barText = progressBarView(row.fraction, columns.bar, stateColor, bar, colors, unicode)
		}
		parts = append(parts, padProgressText(barText, columns.bar))
	}
	parts = append(parts, padProgressTextRight(row.count, columns.count, unicode))
	if columns.rate > 0 {
		parts = append(parts, padProgressTextRight(row.rate, columns.rate, unicode))
	}
	parts = append(parts, padProgressTextRight(elapsedCompact(row.elapsed), columns.elapsed, unicode))
	line := strings.Join(parts, " ")
	return ansi.Truncate(line, width, progressEllipsis(unicode))
}

func renderVerificationProgressRow(row updateProgressRow, width int, activity string, bar progress.Model, colors, unicode bool) string {
	count := row.count
	status := updateRowGlyph(row.state, activity, unicode)
	phase := "Verify"
	name := row.label
	if name == "" || name == "managed files" {
		name = "managed files"
	} else {
		name = path.Base(name)
	}
	state := row.verifyState

	minNameWidth := min(10, ansi.StringWidth(name))
	minimumWidth := func(showStatus, showPhase bool, countText string) int {
		parts := ansi.StringWidth(state) + minNameWidth + ansi.StringWidth(countText)
		partCount := 3
		if showStatus {
			parts += 2
			partCount++
		}
		if showPhase {
			parts += ansi.StringWidth(phase)
			partCount++
		}
		return parts + partCount - 1
	}
	if minimumWidth(true, true, count) > width {
		count = strings.TrimSuffix(count, " files")
	}
	showStatus, showPhase := true, true
	if minimumWidth(showStatus, showPhase, count) > width {
		showPhase = false
	}
	if minimumWidth(showStatus, showPhase, count) > width {
		showStatus = false
	}

	fixedWidth := ansi.StringWidth(state) + ansi.StringWidth(count)
	partCount := 3 // state, filename, count
	if showStatus {
		fixedWidth += 2
		partCount++
	}
	if showPhase {
		fixedWidth += ansi.StringWidth(phase)
		partCount++
	}
	nameWidth := max(0, width-fixedWidth-(partCount-1))
	barWidth := 0
	if nameWidth >= minNameWidth+8 {
		barWidth = min(12, nameWidth-minNameWidth-2)
		if barWidth >= 6 {
			nameWidth -= barWidth + 1
		} else {
			barWidth = 0
		}
	}

	parts := make([]string, 0, 6)
	if showStatus {
		parts = append(parts, padProgressText(status, 2))
	}
	if showPhase {
		parts = append(parts, fitProgressPhase(phase, 6, unicode))
	}
	parts = append(parts, state, truncateProgressText(name, nameWidth, unicode))
	if barWidth > 0 {
		parts = append(parts, progressBarView(row.fraction, barWidth, updateRowColor(row.state), bar, colors, unicode))
	}
	parts = append(parts, count)
	return ansi.Truncate(strings.Join(parts, " "), width, progressEllipsis(unicode))
}

func progressBarView(fraction float64, width int, stateColor string, bar progress.Model, colors, unicode bool) string {
	bar.SetWidth(width)
	if unicode {
		bar.Full, bar.Empty = '━', '─'
	} else {
		bar.Full, bar.Empty = '#', '-'
	}
	if colors {
		bar.FullColor = lipgloss.Color(progressPalette(stateColor))
		bar.EmptyColor = lipgloss.Color("8")
		bar.PercentageStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(progressPalette(stateColor)))
	} else {
		bar.FullColor = lipgloss.NoColor{}
		bar.EmptyColor = lipgloss.NoColor{}
		bar.PercentageStyle = lipgloss.NewStyle()
	}
	return bar.ViewAs(fraction)
}

func updateRowGlyph(state updateRowState, activity string, unicode bool) string {
	if unicode {
		switch state {
		case updateRowActive:
			return activity
		case updateRowComplete:
			return "✓"
		case updateRowWarning:
			return "⚠"
		case updateRowFatal:
			return "✗"
		default:
			return "○"
		}
	}
	switch state {
	case updateRowActive:
		return ">"
	case updateRowComplete:
		return "+"
	case updateRowWarning:
		return "!"
	case updateRowFatal:
		return "x"
	default:
		return "."
	}
}

func updateRowColor(state updateRowState) string {
	switch state {
	case updateRowComplete:
		return "green"
	case updateRowWarning:
		return "yellow"
	case updateRowFatal:
		return "red"
	case updateRowPending:
		return "muted"
	default:
		return "cyan"
	}
}

func progressPalette(color string) string {
	switch color {
	case "green":
		return "2"
	case "yellow":
		return "3"
	case "red":
		return "1"
	case "muted":
		return "8"
	default:
		return "6"
	}
}

func styled(value, color string, bold, enabled bool) string {
	if !enabled {
		return value
	}
	style := lipgloss.NewStyle().Foreground(lipgloss.Color(progressPalette(color)))
	if bold {
		style = style.Bold(true)
	}
	return style.Render(value)
}

func outcomeColor(outcome string) string {
	if strings.Contains(outcome, "failed") {
		return "red"
	}
	if strings.Contains(outcome, "warning") || strings.Contains(outcome, "cancel") {
		return "yellow"
	}
	return "green"
}

func shortProcessingName(operation string) string {
	switch operation {
	case "extract audio":
		return "Extract"
	case "normalize MP3":
		return "Metadata"
	case "repair device MP3":
		return "Repair"
	case "FFprobe audio validation":
		return "FFprobe"
	case "FFmpeg stream copy":
		return "FFmpeg copy"
	case "FFmpeg MP3 encoding":
		return "Encode MP3"
	case "validate media":
		return "Validate"
	default:
		return operation
	}
}

func fitProgressPhase(phase string, width int, unicode bool) string {
	if ansi.StringWidth(phase) <= width {
		return phase
	}
	short := map[string]string{
		"Download": "Dwnld", "Preflight": "Plan", "Retrieved": "Media",
		"FFmpeg copy": "FF copy", "Encode MP3": "MP3 enc",
		"Processed": "Proc", "Prepared": "Ready", "Playlists": "Playls",
		"Signatures": "Sign", "Device state": "State", "Rockbox": "RB",
		"Fetch feeds": "Fetch", "Apply feeds": "Apply", "Transfer": "Xfer",
		"Manifest": "Manif", "Discover": "Find", "Device config": "Device",
		"Warning": "Warn", "Verify": "Verif",
	}
	if replacement := short[phase]; replacement != "" {
		phase = replacement
	}
	if width < 8 && phase == "MP3 enc" {
		phase = "MP3"
	}
	return truncateProgressText(phase, width, unicode)
}

func truncateProgressText(value string, width int, unicode bool) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(value, width, progressEllipsis(unicode))
}

func padProgressText(value string, width int) string {
	used := ansi.StringWidth(value)
	if used >= width {
		return value
	}
	return value + strings.Repeat(" ", width-used)
}

func padProgressTextRight(value string, width int, unicode bool) string {
	used := ansi.StringWidth(value)
	if used >= width {
		return ansi.Truncate(value, width, progressEllipsis(unicode))
	}
	return strings.Repeat(" ", width-used) + value
}

func joinProgressLines(lines []string, width, height int, unicode bool) string {
	for index := range lines {
		lines[index] = ansi.Truncate(lines[index], width, progressEllipsis(unicode))
	}
	if height > 0 && len(lines) > height {
		lines = lines[:height]
	}
	return strings.Join(lines, "\n")
}

func progressEllipsis(unicode bool) string {
	if unicode {
		return "…"
	}
	return "..."
}

func alignProgressHeader(header, elapsedText string, width int, unicode bool) string {
	columnWidth := max(0, width-ansi.StringWidth(elapsedText)-1)
	header = ansi.Truncate(header, columnWidth, progressEllipsis(unicode))
	return padProgressText(header, columnWidth) + " " + elapsedText
}

func takeStrings(values []string, limit int) []string {
	if len(values) <= limit {
		return values
	}
	return values[:limit]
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
