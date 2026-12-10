package main

import (
	"context"
	"fmt"
	"os"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/rss"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	applicationcatalog "github.com/HansMontana/podsync/internal/application/catalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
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
	case "add":
		return addFeed(ctx, args[1:])
	case "remove":
		return removeFeed(ctx, args[1:])
	default:
		return fmt.Errorf("unknown feed command %q\n\n%s", args[0], usageText())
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

func addFeed(ctx context.Context, args []string) error {
	flags := newFlagSet("feed add", "Usage: podsync feed add -d, --device-root PATH -i, --id ID -u, --url URL")
	deviceRoot := flags.StringOption("device-root", "d", hostConfigFromContext(ctx).Device.Root, "mounted iPod root (auto-detected if omitted)")
	id := flags.StringOption("id", "i", "", "source feed ID")
	feedURL := flags.StringOption("url", "u", "", "source feed URL")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	if *id == "" || *feedURL == "" {
		return fmt.Errorf("--id and --url are required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	layout, repository, cfg, verify, err := openMutatingDevice(*deviceRoot, "", true, nil)
	if err != nil {
		return err
	}
	defer repository.Close()
	cfg.Sources = append(cfg.Sources, curation.SourceFeed{ID: *id, URL: *feedURL})
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := saveConfigThenState(
		func() error {
			if err := verify(); err != nil {
				return err
			}
			return tomlconfig.Save(layout.ConfigPath(), cfg)
		},
		func() error {
			if err := verify(); err != nil {
				return err
			}
			return reconcileState(repository, cfg)
		},
	); err != nil {
		return err
	}
	commandLogger("feed").Info(fmt.Sprintf("Added source %s", *id))
	return nil
}

func removeFeed(ctx context.Context, args []string) error {
	flags := newFlagSet("feed remove", "Usage: podsync feed remove -d, --device-root PATH -i, --id ID")
	deviceRoot := flags.StringOption("device-root", "d", hostConfigFromContext(ctx).Device.Root, "mounted iPod root (auto-detected if omitted)")
	id := flags.StringOption("id", "i", "", "source feed ID")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	if *id == "" {
		return fmt.Errorf("--id is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	layout, repository, cfg, verify, err := openMutatingDevice(*deviceRoot, "", true, nil)
	if err != nil {
		return err
	}
	defer repository.Close()
	for _, logical := range cfg.Feeds {
		if logical.Source == *id {
			return fmt.Errorf("source %q is used by logical feed %q", *id, logical.ID)
		}
	}
	updated := cfg.Sources[:0]
	found := false
	removedURL := ""
	for _, source := range cfg.Sources {
		if source.ID == *id {
			found = true
			removedURL = source.URL
			continue
		}
		updated = append(updated, source)
	}
	if !found {
		return fmt.Errorf("source feed %q not found", *id)
	}
	cfg.Sources = updated
	if err := cfg.Validate(); err != nil {
		return err
	}
	current, err := repository.Load()
	if err != nil {
		return err
	}
	remaining := current.Feeds[:0]
	removedIDs := make(map[int64]struct{})
	for _, known := range current.Feeds {
		if known.SameIdentity(catalog.Feed{URL: removedURL}) {
			removedIDs[known.ID] = struct{}{}
			continue
		}
		remaining = append(remaining, known)
	}
	current.Feeds = remaining
	episodes := current.Episodes[:0]
	for _, currentEpisode := range current.Episodes {
		if _, removed := removedIDs[currentEpisode.FeedID]; !removed {
			episodes = append(episodes, currentEpisode)
		}
	}
	current.Episodes = episodes
	if err := verify(); err != nil {
		return fmt.Errorf("verify device before removing feed: %w", err)
	}
	if err := layout.SavePendingFeedRemoval(removedURL); err != nil {
		return fmt.Errorf("record pending feed removal: %w", err)
	}
	if err := tomlconfig.Save(layout.ConfigPath(), cfg); err != nil {
		return fmt.Errorf("save device config: %w", err)
	}
	if err := verify(); err != nil {
		return fmt.Errorf("verify device before saving removed feed state: %w", err)
	}
	if err := repository.Save(current); err != nil {
		return fmt.Errorf("save state after config removal: %w", err)
	}
	if err := verify(); err != nil {
		return fmt.Errorf("verify device before clearing feed removal: %w", err)
	}
	if err := layout.ClearPendingFeedRemoval(); err != nil {
		return fmt.Errorf("clear pending feed removal: %w", err)
	}
	commandLogger("feed").Info(fmt.Sprintf("Removed source %s", *id))
	return nil
}

func saveConfigThenState(saveConfig func() error, saveState func() error) error {
	if err := saveConfig(); err != nil {
		return fmt.Errorf("save device config: %w", err)
	}
	if err := saveState(); err != nil {
		return fmt.Errorf("save state after config save: %w", err)
	}
	return nil
}

func saveStateThenConfig(saveState func() error, saveConfig func() error, restoreState func() error) error {
	if err := saveState(); err != nil {
		return fmt.Errorf("save state: %w", err)
	}
	if err := saveConfig(); err != nil {
		if restoreErr := restoreState(); restoreErr != nil {
			return fmt.Errorf("save device config: %w; restore state: %v", err, restoreErr)
		}
		return fmt.Errorf("save device config: %w; state restored", err)
	}
	return nil
}

func validateConfig(args []string) error {
	flags := newFlagSet("validate-config", "Usage: podsync validate-config -c, --config PATH")
	configPath := flags.StringOption("config", "c", "", "path to podsync TOML configuration")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	if *configPath == "" {
		return fmt.Errorf("--config is required")
	}
	if _, err := tomlconfig.Load(*configPath); err != nil {
		return err
	}
	commandLogger("config").Info("Configuration is valid")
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
	report, err := reconcileDeviceWithLockContext(ctx, *deviceRoot, "", refresh, nil)
	if err != nil {
		return err
	}
	return partialCompletion(report.FailureError())
}

func reconcileDeviceWithLockContext(ctx context.Context, deviceRoot, configPath string, refresh bool, lock *devicefs.Lock) (applicationcatalog.RefreshReport, error) {
	logger := commandLogger("feed")
	logger.Info("Opening device state")
	openStarted := time.Now()
	_, repository, cfg, verify, err := openMutatingDevice(deviceRoot, configPath, true, lock)
	if err != nil {
		return applicationcatalog.RefreshReport{}, err
	}
	defer repository.Close()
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
	progress := newFeedRefreshProgress(logger, len(requests), sourceIDs)
	progress.Start()
	report, err := applicationcatalog.RefreshFeedsWithProgress(ctx, repository, rss.NewReader(httpClientFromContext(ctx)), requests, progress.Handle)
	if err != nil {
		return applicationcatalog.RefreshReport{}, fmt.Errorf("refresh feeds: %w", err)
	}
	return report, nil
}
