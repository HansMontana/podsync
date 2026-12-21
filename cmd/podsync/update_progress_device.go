package main

import (
	"path/filepath"

	"github.com/HansMontana/podsync/internal/adapters/logging"
)

func (progress *updateProgress) SetDeviceReady(root string) {
	progress.mu.Lock()
	progress.snapshot.DeviceReady = true
	progress.snapshot.Device = logging.SanitizeDiagnostic(filepath.Base(filepath.Clean(root)))
	stage := "Loading device configuration"
	if progress.snapshot.VerifyMode {
		stage = "Device ready"
	}
	progress.setStageLocked(stage)
	progress.mu.Unlock()
}
