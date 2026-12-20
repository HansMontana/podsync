package main

import (
	"context"
	"fmt"
	"os"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/adapters/rss"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
)

func refresh(ctx context.Context, args []string) error {
	interactiveCandidate := commandInteractive()
	rendererStarted := false
	if interactiveCandidate {
		defer func() {
			if !rendererStarted {
				setCommandOutputMode(logging.OutputMirror)
				setCommandInteractive(false)
			}
		}()
	}
	flags, _ := newCommandFlagSet("refresh", hostConfigFromContext(ctx))
	if help, err := flags.parse(args, nil); err != nil {
		return err
	} else if help {
		return nil
	}
	plainOutput := commandPlain() || *flags.plain
	run := func(ctx context.Context) error {
		return runRefresh(ctx, *flags.deviceRoot)
	}
	if interactiveCandidate && plainOutput {
		setCommandOutputMode(logging.OutputMirror)
		setCommandInteractive(false)
		interactiveCandidate = false
	}
	if !interactiveCandidate || plainOutput || commandQuiet() {
		return run(ctx)
	}
	invocation := commandInvocation()
	if invocation == nil || invocation.FileError() != nil {
		if invocation != nil && invocation.FileError() != nil {
			setCommandOutputMode(logging.OutputMirror)
			setCommandInteractive(false)
		}
		return run(ctx)
	}
	progressState := newRefreshProgress(time.Now(), invocation.Path())
	progressState.SetStage("Discovering device")
	renderer, err := startUpdateRenderer(progressState)
	if err != nil {
		setCommandOutputMode(logging.OutputMirror)
		setCommandInteractive(false)
		commandLogger("refresh").Warn("Terminal progress unavailable: " + err.Error())
		return run(ctx)
	}
	setCommandOutputMode(logging.OutputFileOnly)
	rendererStarted = true
	return runWithRenderer(ctx, progressState, renderer, invocation, invocation.FileFailure(), run)
}

func runRefresh(ctx context.Context, deviceRoot string) error {
	report, err := reconcileDeviceWithLockContext(ctx, deviceRoot, "", nil, true, nil)
	if err != nil {
		return err
	}
	if progressState := updateProgressFromContext(ctx); progressState != nil {
		progressState.SetRefreshReport(report)
	}
	return partialCompletion(report.FailureError())
}

func reconcileDeviceWithLockContext(ctx context.Context, deviceRoot, configPath string, configContents []byte, refresh bool, lock *devicefs.Lock) (applicationcatalog.RefreshReport, error) {
	logger := commandLogger("feed")
	progressState := updateProgressFromContext(ctx)
	if progressState != nil {
		stage := "Loading device configuration"
		if _, statErr := os.Lstat((devicefs.Layout{Root: deviceRoot}).PendingSyncConfigPath()); statErr == nil {
			stage = "Recovering pending device state"
		}
		progressState.SetStage(stage)
	}
	logger.Info("Opening device state")
	openStarted := time.Now()
	layout, repository, cfg, verify, err := openMutatingDeviceWithContents(deviceRoot, configPath, configContents, true, lock)
	if err != nil {
		return applicationcatalog.RefreshReport{}, err
	}
	defer repository.Close()
	if progressState != nil {
		if !progressState.Snapshot().DeviceReady {
			progressState.SetDeviceReady(layout.Root)
		}
		progressState.SetDeviceConfigReady()
		progressState.SetStage("Reconciling configured feeds")
	}
	logger.Info(fmt.Sprintf("Device state opened in %s", time.Since(openStarted).Round(time.Millisecond)))
	reconcileStarted := time.Now()
	logger.Info("Reconciling feeds")
	deviceCheckStarted := time.Now()
	if err := verify(); err != nil {
		logger.Info(fmt.Sprintf("Device check failed in %s", time.Since(deviceCheckStarted).Round(time.Millisecond)))
		return applicationcatalog.RefreshReport{}, err
	}
	deviceCheckDuration := time.Since(deviceCheckStarted)
	timings, reconcileErr := reconcileStateWithTimings(repository, cfg)
	saveTiming := "Catalog save skipped"
	if timings.SaveAttempted {
		saveTiming = fmt.Sprintf("Catalog save: %s", timings.CatalogSave.Round(time.Millisecond))
		if !timings.Saved {
			saveTiming = fmt.Sprintf("Catalog save failed after %s", timings.CatalogSave.Round(time.Millisecond))
		}
	}
	logger.Info(fmt.Sprintf("Feed reconciliation: %s", time.Since(reconcileStarted).Round(time.Millisecond)))
	logger.Info(fmt.Sprintf("Device verification: %s", deviceCheckDuration.Round(time.Millisecond)))
	logger.Info(fmt.Sprintf("Catalog load: %s", timings.CatalogLoad.Round(time.Millisecond)))
	logger.Info(fmt.Sprintf("Source validation: %s", timings.SourceValidation.Round(time.Millisecond)))
	logger.Info(saveTiming)
	if reconcileErr != nil {
		return applicationcatalog.RefreshReport{}, reconcileErr
	}
	if !refresh {
		logger.Info(fmt.Sprintf("Reconciled %d source feeds", len(cfg.Sources)))
		return applicationcatalog.RefreshReport{}, nil
	}
	logger.Info("Preparing refresh requests")
	requestSetupStarted := time.Now()
	current, err := repository.Load()
	if err != nil {
		return applicationcatalog.RefreshReport{}, err
	}
	requests, err := refreshRequests(current, cfg)
	if err != nil {
		return applicationcatalog.RefreshReport{}, err
	}
	logger.Info(fmt.Sprintf("Refresh requests: %d", len(requests)))
	logger.Info(fmt.Sprintf("Request prep: %s", time.Since(requestSetupStarted).Round(time.Millisecond)))
	sourceIDs := make(map[int64]string, len(requests))
	for index, request := range requests {
		if index < len(cfg.Sources) {
			sourceIDs[request.FeedID] = cfg.Sources[index].ID
		}
	}
	var observe applicationcatalog.RefreshProgressFunc
	if progressState != nil {
		observe = func(event applicationcatalog.RefreshProgress) {
			progressState.HandleRefresh(event, sourceIDs)
		}
	}
	progress := newFeedRefreshProgress(logger, len(requests), sourceIDs, observe)
	progress.Start()
	report, err := applicationcatalog.RefreshFeedsWithProgress(ctx, repository, rss.NewReader(httpClientFromContext(ctx)), requests, progress.Handle)
	if err != nil {
		return applicationcatalog.RefreshReport{}, fmt.Errorf("refresh feeds: %w", err)
	}
	return report, nil
}
