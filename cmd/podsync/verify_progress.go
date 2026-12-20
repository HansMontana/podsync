package main

import "time"

func newVerifyProgress(started time.Time, logPath string) *updateProgress {
	progress := newUpdateProgress(started, logPath)
	progress.snapshot.VerifyMode = true
	progress.snapshot.Stage = "Preparing verification"
	return progress
}
