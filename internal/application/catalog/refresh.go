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

// RefreshFeedsWithProgress reports loading, feed, apply, and save phases.
// Event fields are stage-dependent: Total is the request count on fetch-start
// and feed events; Completed is the cumulative number of fetch/parse requests
// finished, including failed and not-modified requests; FeedID, FeedName, and
// Err identify a feed completion or application failure; Elapsed is set on
// completed load/apply/save events. Feed completion means fetch/parse only.
// Apply stages occur only when at least one result is available, and save
// stages occur only when a catalog save is attempted or skipped. Empty request
// sets have no fetch/apply/save stages. State-load, context, and save errors
// can terminate the sequence without completion events. Callbacks are
// serialized, but concurrent feed events may arrive in completion order and
// callbacks may run before refreshed state is saved.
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
	// Stage determines which other fields are meaningful.
	Stage RefreshProgressStage
	// Completed and Total are cumulative fetch/parse request counts on feed events.
	Completed int
	Total     int
	// FeedID and FeedName identify the feed on feed events.
	FeedID   int64
	FeedName string
	// Err is set for fetch/parse completion failures and apply-failure events.
	Err error
	// Elapsed is set on completed state-load, apply, and save events.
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
