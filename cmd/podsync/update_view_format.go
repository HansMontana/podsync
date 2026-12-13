package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

func compactWarning(warning string) string {
	for _, prefix := range []string{"Feed refresh failed: ", "Episode unavailable: ", "Media processing failed: "} {
		warning = strings.TrimPrefix(warning, prefix)
	}
	words := strings.Fields(warning)
	for index, word := range words {
		if !strings.EqualFold(strings.Trim(word, ":"), "http") || index+1 == len(words) {
			continue
		}
		var prefix []string
		for _, current := range words[:index] {
			if strings.EqualFold(strings.Trim(current, ":"), "temporary") || strings.EqualFold(strings.Trim(current, ":"), "unexpected") || strings.EqualFold(strings.Trim(current, ":"), "status") {
				continue
			}
			prefix = append(prefix, current)
		}
		return strings.TrimSpace(strings.Join(prefix, " ") + " HTTP " + strings.Trim(words[index+1], ":,;"))
	}
	return warning
}

func compactWarningParts(warning string) (string, string) {
	warning = compactWarning(warning)
	if index := strings.Index(strings.ToLower(warning), " http "); index >= 0 {
		return strings.TrimSpace(warning[:index]), strings.TrimSpace(warning[index+1:])
	}
	if index := strings.LastIndex(warning, ": "); index > 0 {
		return strings.TrimSpace(warning[:index]), strings.TrimSpace(warning[index+2:])
	}
	return warning, ""
}

func formatByteCount(bytes, total int64) string {
	if total > 0 {
		scale, unit := byteScale(total)
		if unit == "B" {
			return fmt.Sprintf("%d/%d B", bytes, total)
		}
		return fmt.Sprintf("%s/%s %s", formatByteValue(float64(bytes)/scale), formatByteValue(float64(total)/scale), unit)
	}
	if bytes > 0 {
		return formatBytes(bytes) + " rx"
	}
	return "starting"
}

func formatBytes(bytes int64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	scale, unit := byteScale(bytes)
	return fmt.Sprintf("%.1f %s", float64(bytes)/scale, unit)
}

func byteScale(bytes int64) (float64, string) {
	if bytes < 1024 {
		return 1, "B"
	}
	scale, unit := float64(1), "B"
	for _, next := range []string{"KiB", "MiB", "GiB", "TiB"} {
		scale *= 1024
		unit = next
		if float64(bytes)/scale < 1024 || next == "TiB" {
			return scale, unit
		}
	}
	return scale, unit
}

func formatByteValue(value float64) string {
	if value == math.Round(value) {
		return fmt.Sprintf("%.0f", value)
	}
	return fmt.Sprintf("%.1f", value)
}

func formatRate(bytesPerSecond float64) string {
	if bytesPerSecond <= 0 {
		return ""
	}
	return formatBytes(int64(bytesPerSecond)) + "/s"
}

func recentRate(bytesPerSecond float64, sampledAt time.Time) string {
	if bytesPerSecond <= 0 || sampledAt.IsZero() || time.Since(sampledAt) > 2*time.Second {
		return ""
	}
	return formatRate(bytesPerSecond)
}

func formatCount(value int) string {
	text := fmt.Sprint(value)
	if len(text) <= 3 {
		return text
	}
	var output strings.Builder
	if text[0] == '-' {
		output.WriteByte('-')
		text = text[1:]
	}
	for index, digit := range text {
		if index > 0 && (len(text)-index)%3 == 0 {
			output.WriteByte(',')
		}
		output.WriteRune(digit)
	}
	return output.String()
}

func formatCountUnit(value int, singular, plural string) string {
	unit := plural
	if value == 1 {
		unit = singular
	}
	return formatCount(value) + " " + unit
}

func elapsed(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	return duration.Round(time.Second).String()
}

func elapsedSince(startedAt, completedAt time.Time) time.Duration {
	if startedAt.IsZero() {
		return 0
	}
	if completedAt.IsZero() {
		return time.Since(startedAt)
	}
	return completedAt.Sub(startedAt)
}

func elapsedCompact(duration time.Duration) string {
	if duration <= 0 {
		return ""
	}
	seconds := int(duration.Round(time.Second).Seconds())
	if seconds < 60 {
		return fmt.Sprintf("%02d:%02d", 0, seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}
