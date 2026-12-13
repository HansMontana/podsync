package main

import (
	"context"
	"fmt"
	"os"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/rss"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
)

func feedCommand(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return printCommandHelp("feed")
	}
	if args[0] == "--help" || args[0] == "-h" {
		return printCommandHelp("feed")
	}
	switch args[0] {
	case "list":
		return listFeeds(ctx, args[1:])
	default:
		return fmt.Errorf("unknown feed command\n\n%s", usageText())
	}
}

func listFeeds(ctx context.Context, args []string) error {
	flags := newFlagSet("feed list", "Usage: podsync feed list [-d, --device-root PATH]")
	deviceRoot := flags.StringOption("device-root", "d", hostConfigFromContext(ctx).Device.Root, "mounted iPod root (auto-detected if omitted)")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	_, repository, err := openRepositoryMode(*deviceRoot, true)
	if err != nil {
		return err
	}
	defer repository.Close()
	current, err := repository.Load()
	if err != nil {
		return err
	}
	for _, known := range current.Feeds {
		if _, err := fmt.Fprintf(os.Stdout, "%d\t%s\t%s\n", known.ID, known.Name, known.URL); err != nil {
			return fmt.Errorf("write feed list: %w", err)
		}
	}
	return nil
}

func reconcile(ctx context.Context, args []string, refresh bool) error {
	command := "reconcile"
	usage := "Usage: podsync reconcile [-d, --device-root PATH]"
	if refresh {
		command = "refresh"
		usage = "Usage: podsync refresh [-d, --device-root PATH]"
	}
	flags := newFlagSet(command, usage)
	deviceRoot := flags.StringOption("device-root", "d", hostConfigFromContext(ctx).Device.Root, "mounted iPod root (auto-detected if omitted)")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	report, err := reconcileDeviceWithLockContext(ctx, *deviceRoot, "", nil, refresh, nil)
	if err != nil {
		return err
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
	_, repository, cfg, verify, err := openMutatingDeviceWithContents(deviceRoot, configPath, configContents, true, lock)
	if err != nil {
		return applicationcatalog.RefreshReport{}, err
	}
	defer repository.Close()
	if progressState != nil {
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
