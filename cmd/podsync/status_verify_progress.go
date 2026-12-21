package main

import (
	"context"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
)

func verifyDeviceWithProgress(ctx context.Context, deviceRoot string, report applicationdevice.FileProgressFunc, deviceReady func(string)) (int, error) {
	layout, repository, err := openRepositoryMode(deviceRoot, true)
	if err != nil {
		return 0, err
	}
	defer repository.Close()
	if deviceReady != nil {
		deviceReady(layout.Root)
	}
	managed, err := layout.LoadManagedPaths()
	if err != nil {
		return 0, err
	}
	var progress devicefs.FileProgressFunc
	if report != nil {
		progress = func(event devicefs.FileProgress) {
			report(applicationdevice.FileProgress{
				Phase: event.Phase, Started: event.Started, Completed: event.Completed,
				Total: event.Total, Relative: event.Relative, Err: event.Err,
			})
		}
	}
	if err := devicefs.VerifyManagedFilesWithProgressContext(ctx, layout.Root, managed, progress); err != nil {
		return 0, err
	}
	return len(managed), nil
}
