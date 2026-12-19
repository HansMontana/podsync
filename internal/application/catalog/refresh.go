package catalog

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	domaincatalog "github.com/HansMontana/podsync/internal/domain/catalog"
)

// FeedReader fetches and parses a catalog feed without exposing its transport
// or feed format to the application layer.
type FeedReader interface {
	Fetch(context.Context, domaincatalog.Feed) (FetchResult, error)
	Parse(FetchResult, domaincatalog.Feed) (domaincatalog.Feed, []domaincatalog.Episode, error)
}

// FetchResult contains a fetched feed and its cache metadata.
type FetchResult struct {
	Body         []byte
	ETag         string
	LastModified string
	NotModified  bool
}

// RefreshFeed fetches and persists the current episodes for one feed.
func RefreshFeed(ctx context.Context, repository Repository, reader FeedReader, feedID int64) error {
	return RefreshFeedWithArchive(ctx, repository, reader, feedID, false)
}

// RefreshFeedWithArchive retains known historical episodes for an archive
// feed when the source only exposes a recent window.
func RefreshFeedWithArchive(ctx context.Context, repository Repository, reader FeedReader, feedID int64, archive bool) error {
	current, err := repository.Load()
	if err != nil {
		return fmt.Errorf("load state for feed refresh: %w", err)
	}

	feedIndex := -1
	for i, f := range current.Feeds {
		if f.ID == feedID {
			feedIndex = i
			break
		}
	}
	if feedIndex == -1 {
		return fmt.Errorf("refresh feed %d: feed not found", feedID)
	}

	result, err := reader.Fetch(ctx, current.Feeds[feedIndex])
	if err != nil {
		return err
	}
	if result.NotModified {
		return nil
	}

	refreshedFeed, episodes, err := reader.Parse(result, current.Feeds[feedIndex])
	if err != nil {
		return fmt.Errorf("refresh feed %d: %w", feedID, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	refreshedFeed.ETag = result.ETag
	refreshedFeed.LastModified = result.LastModified
	updated, err := domaincatalog.ApplyRefresh(current, domaincatalog.RefreshResult{Feed: refreshedFeed, Episodes: episodes, Archive: archive})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := repository.Save(updated); err != nil {
		return fmt.Errorf("save refreshed feed %d: %w", feedID, err)
	}
	return nil
}

// RefreshFeeds fetches and persists multiple feeds with one state load and save.
// Refreshed counts requests without a feed-level failure, including not-modified
// feeds; it does not count catalog changes or writes. Feed-level failures are
// returned in the report after successful results are persisted. Fatal
// application errors are returned separately and may prevent a report.
func RefreshFeeds(ctx context.Context, repository Repository, reader FeedReader, requests []RefreshRequest) (RefreshReport, error) {
	return RefreshFeedsWithProgress(ctx, repository, reader, requests, nil)
}

// RefreshFeedsWithProgress reports state, request, apply, and save events.
// Only fields listed for an event stage below are populated; all other fields
// have their zero values:
//
//   - RefreshStateLoadStarted and RefreshApplyStarted carry only Stage.
//   - RefreshStateLoadCompleted, RefreshApplyCompleted, and
//     RefreshSaveCompleted carry Stage and Elapsed.
//   - RefreshFetchStarted carries Stage and Total, the number of requests.
//   - RefreshFeedStarted carries Stage, FeedID, FeedName, and Total. FeedName
//     is the current catalog name and is available only after the requested
//     feed was found.
//   - RefreshFeedCompleted carries Stage, FeedID, Completed, Total, and Err.
//     FeedName is not carried. Completed is the cumulative count of reported
//     request completions, including not-modified responses and lookup, fetch,
//     or parse failures; an unknown feed can complete with Err before a started
//     event. Cancellation may leave it below Total. A nil Err reports only
//     that request-phase outcome, not application or persistence success.
//   - RefreshFeedApplyFailed carries Stage, FeedID, and Err; it does not
//     increment Completed and has no FeedName or Total.
//   - RefreshSaveStarted and RefreshSaveSkipped carry only Stage.
//
// FetchStarted is emitted only after state loads successfully and when there
// are requests. Feed events occur for requests actually dispatched while the
// context remains active. ApplyStarted/Completed occur only when at least one
// non-not-modified result was parsed; individual application failures are
// reported between them. SaveStarted/Completed occur only when a changed
// catalog is saved; SaveSkipped occurs when there were requests but no save
// was needed, including no applicable results. Empty request sets have no
// fetch/apply/save events. Fatal load, cancellation, apply-loop, or save errors
// may terminate the sequence without later completion/report events.
// Callbacks are serialized. Concurrent feed events can arrive in completion
// order, and callbacks can run before refreshed state is saved.
func RefreshFeedsWithProgress(ctx context.Context, repository Repository, reader FeedReader, requests []RefreshRequest, progress RefreshProgressFunc) (RefreshReport, error) {
	if progress != nil {
		progress(RefreshProgress{Stage: RefreshStateLoadStarted})
	}
	stateLoadStarted := time.Now()
	current, err := repository.Load()
	if err != nil {
		return RefreshReport{}, fmt.Errorf("load state for feed refresh: %w", err)
	}
	original := snapshotCatalog(current)
	if progress != nil {
		progress(RefreshProgress{Stage: RefreshStateLoadCompleted, Elapsed: time.Since(stateLoadStarted)})
		if len(requests) > 0 {
			progress(RefreshProgress{Stage: RefreshFetchStarted, Total: len(requests)})
		}
	}
	results, failures, err := fetchRefreshResults(ctx, reader, current, requests, progress)
	if err != nil {
		return RefreshReport{}, err
	}
	failuresByFeed := make(map[int64]error, len(failures))
	for _, failure := range failures {
		failuresByFeed[failure.FeedID] = failure.Err
	}
	if len(results) > 0 {
		if progress != nil {
			progress(RefreshProgress{Stage: RefreshApplyStarted})
		}
		applyStarted := time.Now()
		for _, result := range results {
			if err := ctx.Err(); err != nil {
				return RefreshReport{}, err
			}
			candidate, applyErr := domaincatalog.ApplyRefresh(snapshotCatalog(current), result)
			if applyErr != nil {
				failuresByFeed[result.Feed.ID] = applyErr
				if progress != nil {
					progress(RefreshProgress{Stage: RefreshFeedApplyFailed, FeedID: result.Feed.ID, Err: applyErr})
				}
				continue
			}
			current = candidate
		}
		if progress != nil {
			progress(RefreshProgress{Stage: RefreshApplyCompleted, Elapsed: time.Since(applyStarted)})
		}
	}
	if len(results) > 0 {
		if err := ctx.Err(); err != nil {
			return RefreshReport{}, err
		}
		if sameCatalog(original, current) {
			if progress != nil {
				progress(RefreshProgress{Stage: RefreshSaveSkipped})
			}
		} else {
			if progress != nil {
				progress(RefreshProgress{Stage: RefreshSaveStarted})
			}
			saveStarted := time.Now()
			if err := repository.Save(current); err != nil {
				return RefreshReport{}, fmt.Errorf("save refreshed feeds: %w", err)
			}
			if progress != nil {
				progress(RefreshProgress{Stage: RefreshSaveCompleted, Elapsed: time.Since(saveStarted)})
			}
		}
	} else if len(requests) > 0 && progress != nil {
		progress(RefreshProgress{Stage: RefreshSaveSkipped})
	}
	orderedFailures := make([]RefreshFailure, 0, len(failuresByFeed))
	for _, request := range requests {
		if failure, exists := failuresByFeed[request.FeedID]; exists {
			orderedFailures = append(orderedFailures, RefreshFailure{FeedID: request.FeedID, Err: failure})
		}
	}
	return RefreshReport{Refreshed: len(requests) - len(orderedFailures), Failures: orderedFailures}, nil
}

// snapshotCatalog retains feeds while ApplyRefresh replaces feed entries and episode slices.
func snapshotCatalog(current domaincatalog.Catalog) domaincatalog.Catalog {
	return domaincatalog.Catalog{
		Feeds:    append([]domaincatalog.Feed(nil), current.Feeds...),
		Episodes: append([]domaincatalog.Episode(nil), current.Episodes...),
	}
}

// sameCatalog compares persisted episode content by identity, independent of RSS ordering.
func sameCatalog(first, second domaincatalog.Catalog) bool {
	if len(first.Feeds) != len(second.Feeds) || len(first.Episodes) != len(second.Episodes) {
		return false
	}
	for index, feed := range first.Feeds {
		if second.Feeds[index] != feed {
			return false
		}
	}
	episodes := make(map[string]*domaincatalog.Episode, len(first.Episodes))
	for index := range first.Episodes {
		episode := &first.Episodes[index]
		episodes[episode.IdentityKey()] = episode
	}
	for index := range second.Episodes {
		episode := &second.Episodes[index]
		previous, exists := episodes[episode.IdentityKey()]
		if !exists || !sameEpisode(*previous, *episode) {
			return false
		}
	}
	return true
}

func sameEpisode(first, second domaincatalog.Episode) bool {
	return first.FeedID == second.FeedID &&
		first.GUID == second.GUID &&
		first.Title == second.Title &&
		first.Author == second.Author &&
		first.Description == second.Description &&
		first.Enclosure == second.Enclosure &&
		first.PublishedAt.Equal(second.PublishedAt) &&
		first.Duration == second.Duration
}

const refreshWorkers = 4

func fetchRefreshResults(ctx context.Context, reader FeedReader, current domaincatalog.Catalog, requests []RefreshRequest, progress RefreshProgressFunc) ([]domaincatalog.RefreshResult, []RefreshFailure, error) {
	if len(requests) == 0 {
		return nil, nil, nil
	}
	parentCtx := ctx
	workerCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()
	results := make([]domaincatalog.RefreshResult, len(requests))
	valid := make([]bool, len(requests))
	completed := make([]bool, len(requests))
	failures := make([]RefreshFailure, len(requests))
	jobs := make(chan int)
	var workers sync.WaitGroup
	var progressMu sync.Mutex
	progressCompleted := 0
	workerCount := refreshWorkers
	if len(requests) < workerCount {
		workerCount = len(requests)
	}
	for i := 0; i < workerCount; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				if workerCtx.Err() != nil {
					continue
				}
				request := requests[index]
				known, err := findFeed(current, request.FeedID)
				if err == nil {
					if progress != nil && parentCtx.Err() == nil {
						progressMu.Lock()
						progress(RefreshProgress{Stage: RefreshFeedStarted, Total: len(requests), FeedID: request.FeedID, FeedName: known.Name})
						progressMu.Unlock()
					}
					response, fetchErr := reader.Fetch(workerCtx, known)
					if fetchErr != nil {
						err = fetchErr
					} else if !response.NotModified {
						var episodes []domaincatalog.Episode
						var refreshed domaincatalog.Feed
						refreshed, episodes, err = reader.Parse(response, known)
						if err == nil {
							refreshed.ETag = response.ETag
							refreshed.LastModified = response.LastModified
							results[index] = domaincatalog.RefreshResult{Feed: refreshed, Episodes: episodes, Archive: request.Archive}
							// Each job owns a distinct result slot; application remains ordered below.
							valid[index] = true
						}
					} else {
						completed[index] = true
					}
				}
				if err != nil {
					if parentCtx.Err() == nil {
						failures[index] = RefreshFailure{FeedID: request.FeedID, Err: err}
						completed[index] = true
					}
				}
				if progress != nil && parentCtx.Err() == nil {
					progressMu.Lock()
					progressCompleted++
					progress(RefreshProgress{Stage: RefreshFeedCompleted, Completed: progressCompleted, Total: len(requests), FeedID: request.FeedID, Err: err})
					progressMu.Unlock()
				}
			}
		}()
	}
	for index := range requests {
		select {
		case jobs <- index:
		case <-workerCtx.Done():
			break
		}
		if workerCtx.Err() != nil {
			break
		}
	}
	close(jobs)
	workers.Wait()
	if err := parentCtx.Err(); err != nil {
		return nil, nil, err
	}
	ordered := make([]domaincatalog.RefreshResult, 0, len(requests))
	orderedFailures := make([]RefreshFailure, 0)
	for index := range results {
		if valid[index] {
			ordered = append(ordered, results[index])
		}
		if completed[index] && failures[index].Err != nil {
			orderedFailures = append(orderedFailures, failures[index])
		}
	}
	return ordered, orderedFailures, nil
}

type RefreshReport struct {
	// Refreshed is the number of requested feeds without a feed-level failure;
	// not-modified responses count as refreshed even when no catalog save occurs.
	Refreshed int
	// Failures contains fetch, parse, and application failures in request order.
	Failures []RefreshFailure
}

type RefreshProgress struct {
	// Stage identifies the event and determines which other fields are meaningful.
	Stage RefreshProgressStage
	// Completed is the cumulative number of RefreshFeedCompleted events reported;
	// it is zero on all other stages and can be less than Total after cancellation.
	Completed int
	// Total is the request count on RefreshFetchStarted and per-feed events.
	Total int
	// FeedID identifies the requested feed on feed-start/completion events and
	// the candidate feed on apply-failure events. FeedName is populated only on
	// RefreshFeedStarted, after the feed was found in the catalog.
	FeedID   int64
	FeedName string
	// Err is populated on RefreshFeedCompleted for lookup, fetch, or parse
	// failures, and on RefreshFeedApplyFailed for catalog-application failures.
	Err error
	// Elapsed is populated only on completed state-load, apply, and save events.
	Elapsed time.Duration
}

type RefreshProgressFunc func(RefreshProgress)

type RefreshProgressStage uint8

const (
	RefreshStateLoadStarted RefreshProgressStage = iota + 1
	RefreshStateLoadCompleted
	RefreshFetchStarted
	RefreshFeedStarted
	RefreshFeedCompleted
	RefreshFeedApplyFailed
	RefreshApplyStarted
	RefreshApplyCompleted
	RefreshSaveStarted
	RefreshSaveCompleted
	RefreshSaveSkipped
)

func (r RefreshReport) FailureError() error {
	if len(r.Failures) == 0 {
		return nil
	}
	errs := make([]error, len(r.Failures))
	for i, failure := range r.Failures {
		errs[i] = failure
	}
	return fmt.Errorf("refresh incomplete: %w", errors.Join(errs...))
}

type RefreshFailure struct {
	FeedID int64
	Err    error
}

func (f RefreshFailure) Error() string {
	return fmt.Sprintf("refresh feed %d: %v", f.FeedID, f.Err)
}

func (f RefreshFailure) Unwrap() error {
	return f.Err
}

type RefreshRequest struct {
	FeedID  int64
	Archive bool
}

func findFeed(current domaincatalog.Catalog, feedID int64) (domaincatalog.Feed, error) {
	for _, known := range current.Feeds {
		if known.ID == feedID {
			return known, nil
		}
	}
	return domaincatalog.Feed{}, fmt.Errorf("refresh feed %d: feed not found", feedID)
}
