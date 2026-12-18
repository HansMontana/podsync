package device

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

const episodeDownloadWorkers = 4

type acquisitionOutcome struct {
	media  deviceport.DownloadedMedia
	source deviceport.MediaSource
	target string
	paths  []string
	err    error
}

type acquisitionBatchResult struct {
	outcomes     map[*episodePreparation]acquisitionOutcome
	processing   chan struct{}
	fatal        error
	fatalEpisode catalog.Episode
}

type acquisitionGroup struct {
	items []*episodePreparation
}

type acquisitionGroupResult struct {
	outcomes     map[*episodePreparation]acquisitionOutcome
	fatal        error
	fatalEpisode catalog.Episode
}

func acquireEpisodeBatch(ctx context.Context, client *http.Client, stagingDir string, items []*episodePreparation, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions) acquisitionBatchResult {
	return acquireEpisodeBatchWithWorkers(ctx, client, stagingDir, items, feedNames, resolver, options, episodeDownloadWorkers)
}

func acquireEpisodeBatchWithWorkers(ctx context.Context, client *http.Client, stagingDir string, items []*episodePreparation, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, workerLimit int) acquisitionBatchResult {
	if workerLimit < 1 {
		workerLimit = 1
	}
	result := acquisitionBatchResult{outcomes: make(map[*episodePreparation]acquisitionOutcome), processing: make(chan struct{}, 1)}
	var jobs []*acquisitionGroup
	groupIndexes := make(map[string]int)
	for _, item := range items {
		if item.state != episodePending || (item.action != PreparationCache && item.action != PreparationDownload) {
			continue
		}
		key := acquisitionKey(item.episode)
		groupIndex, exists := groupIndexes[key]
		if !exists {
			groupIndex = len(jobs)
			groupIndexes[key] = groupIndex
			jobs = append(jobs, &acquisitionGroup{})
		}
		jobs[groupIndex].items = append(jobs[groupIndex].items, item)
		reportPreparation(options.ReportPreparation, PreparationEvent{
			Stage: PreparationAcquisitionQueued, Episode: item.episode, Action: item.action,
		})
	}
	if len(jobs) == 0 {
		return result
	}

	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var callbackMu sync.Mutex
	emit := func(event PreparationEvent) {
		callbackMu.Lock()
		reportPreparation(options.ReportPreparation, event)
		callbackMu.Unlock()
	}
	type completedJob struct {
		server string
		result acquisitionGroupResult
	}
	completedJobs := make(chan completedJob, workerLimit)
	activeServers := make(map[string]struct{}, workerLimit)
	pending := append([]*acquisitionGroup(nil), jobs...)
	var workers sync.WaitGroup
	var fatalMu sync.Mutex
	var fatal error
	var fatalEpisode catalog.Episode
	running := 0
	stopDispatch := false
	done := workerCtx.Done()

	for running > 0 || len(pending) > 0 {
		if workerCtx.Err() != nil && !stopDispatch {
			stopDispatch = true
			if ctx.Err() != nil {
				result.fatal = ctx.Err()
			}
		}
		for !stopDispatch && running < workerLimit && len(pending) > 0 {
			selected := -1
			var server string
			for index, group := range pending {
				server = enclosureServerKey(group.items[0].episode.Enclosure.URL, group.items[0].episode.IdentityKey()+strconv.Itoa(index))
				if _, busy := activeServers[server]; !busy {
					selected = index
					break
				}
			}
			if selected < 0 {
				break
			}
			group := pending[selected]
			server = enclosureServerKey(group.items[0].episode.Enclosure.URL, group.items[0].episode.IdentityKey()+strconv.Itoa(selected))
			pending = append(pending[:selected], pending[selected+1:]...)
			activeServers[server] = struct{}{}
			running++
			workers.Add(1)
			go func(group *acquisitionGroup, server string) {
				defer workers.Done()
				leader := group.items[0]
				emit(PreparationEvent{Stage: PreparationAcquisitionStarted, Episode: leader.episode, Action: leader.action})
				groupResult := acquirePreparedGroup(workerCtx, client, stagingDir, group, feedNames, resolver, options.MediaOps, result.processing, emit)
				fatalErr, failedEpisode := groupResult.fatal, groupResult.fatalEpisode
				if fatalErr == nil {
					for _, item := range group.items {
						if outcome := groupResult.outcomes[item]; outcome.err != nil && isHostResourceFailure(outcome.err) {
							fatalErr, failedEpisode = outcome.err, item.episode
							break
						}
					}
				}
				emit(acquisitionWorkerCompletedEvent(group, groupResult, fatalErr))
				if fatalErr != nil && isHostResourceFailure(fatalErr) {
					fatalMu.Lock()
					if fatal == nil {
						fatal = fatalErr
						fatalEpisode = failedEpisode
					}
					fatalMu.Unlock()
					cancel()
				}
				completedJobs <- completedJob{server: server, result: groupResult}
			}(group, server)
		}

		if running == 0 {
			break
		}
		select {
		case completed := <-completedJobs:
			for item, outcome := range completed.result.outcomes {
				result.outcomes[item] = outcome
			}
			delete(activeServers, completed.server)
			running--
		case <-done:
			done = nil
			if ctx.Err() != nil {
				stopDispatch = true
				result.fatal = ctx.Err()
				cancel()
			} else {
				fatalMu.Lock()
				result.fatal = fatal
				result.fatalEpisode = fatalEpisode
				fatalMu.Unlock()
				stopDispatch = true
			}
		}
	}
	workers.Wait()
	draining := true
	for draining {
		select {
		case completed := <-completedJobs:
			for item, outcome := range completed.result.outcomes {
				result.outcomes[item] = outcome
			}
		default:
			draining = false
		}
	}

	if ctx.Err() != nil {
		result.fatal = ctx.Err()
	} else if result.fatal == nil {
		fatalMu.Lock()
		result.fatal = fatal
		result.fatalEpisode = fatalEpisode
		fatalMu.Unlock()
	}
	return result
}

func acquirePreparedEpisode(ctx context.Context, client *http.Client, stagingDir string, item *episodePreparation, feedNames map[int64]string, resolver PathResolver, operations MediaOperations, processing chan struct{}, emit PreparationReporter) acquisitionOutcome {
	networkAttempted := false
	candidate := item.cacheCandidate
	media, _, err := operations.AcquireEpisode(ctx, client, item.episode, stagingDir, candidate, func(event deviceport.MediaAcquisitionEvent) {
		if event.Stage == deviceport.MediaAcquisitionDownloadStarted {
			networkAttempted = true
		}
		emitAcquisitionProgress(emit, item, event)
	})
	item.cacheCandidate = nil
	source := media.Source
	if source == "" && (networkAttempted || err == nil) {
		source = deviceport.MediaSourceNetwork
	}
	emit(PreparationEvent{Stage: PreparationAcquisitionCompleted, Episode: item.episode, Action: item.action, Source: source, Err: err})
	if err != nil {
		outcome := acquisitionOutcome{media: media, source: source, err: err}
		if media.Path != "" {
			outcome.paths = append(outcome.paths, media.Path)
		}
		return outcome
	}
	emitAcquired(emit, item, source, false)
	return prepareAcquiredEpisode(ctx, stagingDir, item, feedNames, resolver, operations, media, source, processing, emit)
}

func acquirePreparedGroup(ctx context.Context, client *http.Client, stagingDir string, group *acquisitionGroup, feedNames map[int64]string, resolver PathResolver, operations MediaOperations, processing chan struct{}, emit PreparationReporter) acquisitionGroupResult {
	result := acquisitionGroupResult{outcomes: make(map[*episodePreparation]acquisitionOutcome, len(group.items))}
	leader := group.items[0]
	leaderCandidate := leader.cacheCandidate
	for _, item := range group.items[1:] {
		if item.cacheCandidate != nil {
			operations.ReleaseCacheCandidate(item.episode, *item.cacheCandidate)
			item.cacheCandidate = nil
		}
	}
	networkAttempted := false
	original, _, acquireErr := operations.AcquireEpisode(ctx, client, leader.episode, stagingDir, leaderCandidate, func(event deviceport.MediaAcquisitionEvent) {
		if event.Stage == deviceport.MediaAcquisitionDownloadStarted {
			networkAttempted = true
		}
		emitAcquisitionProgress(emit, leader, event)
	})
	leader.cacheCandidate = nil
	source := original.Source
	if source == "" && (networkAttempted || acquireErr == nil) {
		source = deviceport.MediaSourceNetwork
	}
	for index, item := range group.items {
		emit(PreparationEvent{Stage: PreparationAcquisitionCompleted, Episode: item.episode, Action: item.action, Source: source, Err: acquireErr, SharedAcquisition: index > 0})
	}
	if acquireErr != nil {
		for index, item := range group.items {
			outcome := acquisitionOutcome{media: original, source: source, err: acquireErr}
			if index == 0 && original.Path != "" {
				outcome.paths = append(outcome.paths, original.Path)
			}
			result.outcomes[item] = outcome
		}
		return result
	}
	for index, item := range group.items {
		emitAcquired(emit, item, source, index > 0)
	}

	paths := make([]string, len(group.items))
	paths[0] = original.Path
	for index := 1; index < len(group.items); index++ {
		clonePath, cloneErr := cloneAcquiredMedia(ctx, original.Path, stagingDir)
		if cloneErr != nil {
			result.fatal = cloneErr
			result.fatalEpisode = group.items[index].episode
			for itemIndex, item := range group.items {
				outcome := acquisitionOutcome{media: original, source: source, err: cloneErr}
				if paths[itemIndex] != "" {
					outcome.media.Path = paths[itemIndex]
					outcome.paths = append(outcome.paths, paths[itemIndex])
				}
				result.outcomes[item] = outcome
			}
			return result
		}
		paths[index] = clonePath
	}

	cacheOriginal := original.CacheOriginal
	for index, item := range group.items {
		media := original
		media.Path = paths[index]
		if index > 0 {
			media.CacheOriginal = cacheOriginal
		}
		if err := ctx.Err(); err != nil {
			outcome := acquisitionOutcome{media: media, source: source, paths: []string{paths[index]}, err: err}
			result.outcomes[item] = outcome
			continue
		}
		outcome := prepareAcquiredEpisode(ctx, stagingDir, item, feedNames, resolver, operations, media, source, processing, emit)
		result.outcomes[item] = outcome
		if !outcome.media.CacheOriginal {
			cacheOriginal = false
		}
	}
	return result
}

func emitAcquired(emit PreparationReporter, item *episodePreparation, source deviceport.MediaSource, shared bool) {
	if source == "" {
		return
	}
	emit(PreparationEvent{Stage: PreparationAcquired, Episode: item.episode, Action: item.action, Source: source, SharedAcquisition: shared})
}

func emitAcquisitionProgress(emit PreparationReporter, item *episodePreparation, event deviceport.MediaAcquisitionEvent) {
	var stage PreparationStage
	switch event.Stage {
	case deviceport.MediaAcquisitionCacheStarted:
		stage = PreparationCacheRetrievalStarted
	case deviceport.MediaAcquisitionCacheCompleted:
		stage = PreparationCacheRetrievalCompleted
	case deviceport.MediaAcquisitionDownloadStarted:
		stage = PreparationDownloadStarted
	case deviceport.MediaAcquisitionDownloadProgress:
		stage = PreparationDownloadProgress
	case deviceport.MediaAcquisitionDownloadCompleted:
		stage = PreparationDownloadCompleted
	default:
		return
	}
	emit(PreparationEvent{Stage: stage, Episode: item.episode, Action: item.action, Bytes: event.Bytes, TotalBytes: event.TotalBytes, Err: event.Err})
}

func prepareAcquiredEpisode(ctx context.Context, stagingDir string, item *episodePreparation, feedNames map[int64]string, resolver PathResolver, operations MediaOperations, media deviceport.DownloadedMedia, source deviceport.MediaSource, processing chan struct{}, emit PreparationReporter) acquisitionOutcome {
	outcome := acquisitionOutcome{media: media, source: source}
	if media.Path != "" {
		outcome.paths = append(outcome.paths, media.Path)
	} else {
		outcome.err = fmt.Errorf("episode %q acquisition returned no staged media", item.episode.Title)
		return outcome
	}
	if media.VideoCandidate {
		emit(PreparationEvent{Stage: PreparationProcessingQueued, Episode: item.episode, Action: item.action, Operation: ProcessingExtractAudio, Source: source})
		if err := acquireProcessingSlot(ctx, processing); err != nil {
			emit(PreparationEvent{Stage: PreparationProcessingCancelled, Episode: item.episode, Action: item.action, Operation: ProcessingExtractAudio, Source: source, Err: err})
			outcome.err = err
			return outcome
		}
		emit(PreparationEvent{Stage: PreparationProcessingStarted, Episode: item.episode, Action: item.action, Operation: ProcessingExtractAudio, Source: source})
		prepared, _, prepareErr := operations.PrepareEpisode(ctx, item.episode, stagingDir, media, func(detail deviceport.MediaProcessingEvent) {
			emit(PreparationEvent{
				Stage: PreparationProcessingDetail, Episode: item.episode, Action: item.action,
				Operation: ProcessingExtractAudio, Detail: detail.Name,
				DetailStarted: detail.Stage == deviceport.MediaProcessingStarted, Err: detail.Err,
			})
		})
		emit(PreparationEvent{Stage: PreparationProcessingCompleted, Episode: item.episode, Action: item.action, Operation: ProcessingExtractAudio, Source: source, Err: prepareErr})
		releaseProcessingSlot(processing)
		if prepared.Path != "" && prepared.Path != media.Path {
			outcome.paths = append(outcome.paths, prepared.Path)
		}
		if prepareErr != nil {
			outcome.media = prepared
			outcome.err = prepareErr
			return outcome
		}
		if prepared.Path != media.Path {
			if removeErr := os.Remove(media.Path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				outcome.media = prepared
				outcome.err = fmt.Errorf("remove staged original media for %q: %w", item.episode.Title, removeErr)
				return outcome
			}
			outcome.paths = removeStagedPath(outcome.paths, media.Path)
		}
		media = prepared
		if media.Path == "" {
			outcome.err = fmt.Errorf("episode %q preparation returned no staged media", item.episode.Title)
			return outcome
		}
	}
	outcome.media = media
	target, err := downloadedPath(resolver, item.episode, media)
	if err != nil {
		outcome.err = err
		return outcome
	}
	outcome.target = target
	if isMP3(item.episode, target) {
		emit(PreparationEvent{Stage: PreparationProcessingQueued, Episode: item.episode, Action: item.action, Operation: ProcessingNormalizeMP3, Source: source})
		if err := acquireProcessingSlot(ctx, processing); err != nil {
			emit(PreparationEvent{Stage: PreparationProcessingCancelled, Episode: item.episode, Action: item.action, Operation: ProcessingNormalizeMP3, Source: source, Err: err})
			outcome.err = err
			return outcome
		}
		emit(PreparationEvent{Stage: PreparationProcessingStarted, Episode: item.episode, Action: item.action, Operation: ProcessingNormalizeMP3, Source: source})
		_, err = operations.NormalizeMP3(ctx, media.Path, feedNames[item.episode.FeedID], item.episode)
		emit(PreparationEvent{Stage: PreparationProcessingCompleted, Episode: item.episode, Action: item.action, Operation: ProcessingNormalizeMP3, Source: source, Err: err})
		releaseProcessingSlot(processing)
		if err != nil {
			outcome.err = err
		}
	}
	return outcome
}

func acquireProcessingSlot(ctx context.Context, processing chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case processing <- struct{}{}:
		if err := ctx.Err(); err != nil {
			releaseProcessingSlot(processing)
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseProcessingSlot(processing chan struct{}) {
	<-processing
}

func cloneAcquiredMedia(ctx context.Context, sourcePath, stagingDir string) (string, error) {
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", fmt.Errorf("create staging directory for shared media: %w", err)
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		return "", fmt.Errorf("open shared staged media: %w", err)
	}
	defer source.Close()
	clone, err := os.CreateTemp(stagingDir, "podsync-shared-media-*")
	if err != nil {
		return "", fmt.Errorf("create episode media copy: %w", err)
	}
	clonePath := clone.Name()
	if _, err := io.Copy(clone, acquisitionContextReader{ctx: ctx, reader: source}); err != nil {
		_ = clone.Close()
		_ = os.Remove(clonePath)
		return "", fmt.Errorf("copy shared episode media: %w", err)
	}
	if err := clone.Close(); err != nil {
		_ = os.Remove(clonePath)
		return "", fmt.Errorf("close episode media copy: %w", err)
	}
	return clonePath, nil
}

type acquisitionContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (reader acquisitionContextReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.reader.Read(buffer)
}

func acquisitionKey(episode catalog.Episode) string {
	enclosure := episode.Enclosure
	if enclosure.URL == "" {
		return fmt.Sprintf("%s:%d", episode.IdentityKey(), episode.FeedID)
	}
	return fmt.Sprintf("%d:%s:%d:%s:%d", len(enclosure.URL), enclosure.URL, len(enclosure.Type), enclosure.Type, enclosure.Length)
}

func enclosureServerKey(raw, fallback string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return "invalid-" + fallback
	}
	port := parsed.Port()
	if port == "" {
		if strings.EqualFold(parsed.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(strings.ToLower(parsed.Hostname()), port)
}

func removeStagedPath(paths []string, removed string) []string {
	for index, path := range paths {
		if path == removed {
			return append(paths[:index], paths[index+1:]...)
		}
	}
	return paths
}
