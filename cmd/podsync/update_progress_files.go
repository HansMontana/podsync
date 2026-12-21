package main

import (
	"time"

	"github.com/HansMontana/podsync/internal/adapters/logging"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
)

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
	if progress.snapshot.CurrentFilePhase != event.Phase || progress.snapshot.CurrentBatch != event.Batch {
		progress.snapshot.CurrentPhaseStartedAt = current.startedAt
	}
	completedFile := event.Completed > current.completed
	if event.Completed > current.completed {
		current.completed = event.Completed
	}
	if event.Started {
		current.relative = logging.SanitizeDiagnostic(event.Relative)
		current.currentStartedAt = time.Now()
		current.currentCompletedAt = time.Time{}
		current.currentActive = true
		current.bytes = 0
		current.totalBytes = event.TotalBytes
		current.bytesPerSecond = 0
		current.lastSampleBytes = 0
		current.lastSampleAt = current.currentStartedAt
		current.currentError = ""
	} else if event.Relative != "" {
		current.relative = logging.SanitizeDiagnostic(event.Relative)
		if event.Phase == "copy" && event.Bytes > current.bytes {
			progress.snapshot.DeviceBytesCopied += event.Bytes - current.bytes
		}
		if event.Bytes >= current.bytes {
			current.bytes = event.Bytes
		}
		if event.Phase == "copy" {
			now := time.Now()
			if elapsed := now.Sub(current.lastSampleAt); elapsed >= progressRateSamplingInterval {
				if delta := current.bytes - current.lastSampleBytes; delta > 0 {
					current.bytesPerSecond = float64(delta) / elapsed.Seconds()
					current.lastSampleBytes = current.bytes
					current.lastSampleAt = now
				}
			}
			if progress.deviceRateAt.IsZero() {
				progress.deviceRateAt = now
				progress.deviceRateBytes = progress.snapshot.DeviceBytesCopied
			} else if elapsed := now.Sub(progress.deviceRateAt); elapsed >= progressRateSamplingInterval {
				if delta := progress.snapshot.DeviceBytesCopied - progress.deviceRateBytes; delta > 0 {
					progress.snapshot.DeviceBytesPerSecond = float64(delta) / elapsed.Seconds()
					progress.snapshot.DeviceRateSampleAt = now
					progress.deviceRateBytes = progress.snapshot.DeviceBytesCopied
					progress.deviceRateAt = now
				}
			}
		}
		if event.TotalBytes > 0 {
			current.totalBytes = event.TotalBytes
		}
	}
	if completedFile {
		current.currentActive = false
		current.currentCompletedAt = time.Now()
	}
	if current.total > 0 && current.completed >= current.total && current.completedAt.IsZero() {
		current.completedAt = time.Now()
	}
	if event.Relative == "" && event.Completed == 0 && !event.Started {
		current.relative = ""
		current.currentActive = false
		current.bytes = 0
		current.totalBytes = 0
		current.currentError = ""
	}
	if event.Err != nil {
		current.currentError = logging.SanitizeDiagnostic(event.Err.Error())
		current.currentActive = false
		current.currentCompletedAt = time.Now()
		if current.completedAt.IsZero() {
			current.completedAt = current.currentCompletedAt
		}
	}
	if event.Unchanged {
		current.currentActive = false
		current.currentCompletedAt = time.Now()
		current.completedAt = current.currentCompletedAt
	}
	progress.fileProgress[key] = current
	progress.setStageLocked(fileProgressLabel(event.Phase))
	progress.snapshot.CurrentCopy = current.relative
	progress.snapshot.CurrentFilePhase = event.Phase
	progress.snapshot.CurrentFileStartedAt = current.currentStartedAt
	progress.snapshot.CurrentFileCompletedAt = current.currentCompletedAt
	progress.snapshot.CurrentFileActive = current.currentActive
	progress.snapshot.CurrentFileBytes = current.bytes
	progress.snapshot.CurrentFileTotalBytes = current.totalBytes
	progress.snapshot.CurrentFileBytesPerSecond = current.bytesPerSecond
	progress.snapshot.CurrentFileRateSampleAt = current.lastSampleAt
	progress.snapshot.CurrentFileError = current.currentError
	progress.snapshot.CurrentBatch = event.Batch
	progress.snapshot.CurrentBatchStartedAt = current.startedAt
	progress.snapshot.CurrentBatchCompletedAt = current.completedAt
	progress.snapshot.CurrentPhaseCompletedAt = current.completedAt
	if event.Phase == "manifest" {
		switch {
		case event.Err != nil:
			progress.snapshot.ManifestState = "failed"
		case event.Unchanged:
			progress.snapshot.ManifestState = "unchanged"
		case event.Started:
			progress.snapshot.ManifestState = "saving"
		case event.Completed > 0:
			progress.snapshot.ManifestState = "saved"
		}
	}
	if event.Phase == "verify" {
		progress.snapshot.VerificationObserved = true
		progress.snapshot.VerificationTotal = event.Total
		progress.snapshot.VerificationCompleted = event.Completed
		progress.snapshot.VerifiedFiles = event.Completed
		if event.Err != nil {
			progress.snapshot.VerificationFailedPath = logging.SanitizeDiagnostic(event.Relative)
		} else if event.Relative != "" && event.Completed > 0 {
			progress.snapshot.CurrentVerification = logging.SanitizeDiagnostic(event.Relative)
		}
	}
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
	case "manifest":
		return "Saving managed-files manifest"
	case "verify":
		return "Verifying managed files"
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
