package device

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func acquisitionTestItems(total int, resolver PathResolver, urlFor func(int) string) []*episodePreparation {
	items := make([]*episodePreparation, total)
	for index := range items {
		episode := catalog.Episode{
			FeedID: 1, GUID: fmt.Sprintf("episode-%d", index), Title: fmt.Sprintf("Episode %d", index),
			Enclosure: catalog.Enclosure{URL: urlFor(index), Type: "audio/ogg", Length: 5},
		}
		items[index] = &episodePreparation{episode: episode, relative: resolver.RelativePathFor(episode), action: PreparationDownload}
	}
	return items
}

func removeAcquisitionTestFiles(batch acquisitionBatchResult) {
	for _, outcome := range batch.outcomes {
		for _, path := range outcome.paths {
			_ = os.Remove(path)
		}
	}
}

type gatedMediaOperations struct {
	started  chan catalog.Episode
	release  <-chan struct{}
	failures map[string]error
	active   atomic.Int32
	maximum  atomic.Int32
}

func (*gatedMediaOperations) MaxDownloadSize() int64 {
	return testMaxDownloadSize
}

func (*gatedMediaOperations) ReleaseCacheCandidate(catalog.Episode, deviceport.CachedMediaCandidate) {
}

func (operations *gatedMediaOperations) ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	return deviceport.CachedMediaCandidate{}, false, nil
}

func (operations *gatedMediaOperations) AcquireEpisode(ctx context.Context, _ *http.Client, episode catalog.Episode, staging string, _ *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	active := operations.active.Add(1)
	for maximum := operations.maximum.Load(); active > maximum; maximum = operations.maximum.Load() {
		if operations.maximum.CompareAndSwap(maximum, active) {
			break
		}
	}
	defer operations.active.Add(-1)
	operations.started <- episode
	if err := operations.failures[episode.GUID]; err != nil {
		return deviceport.DownloadedMedia{Source: deviceport.MediaSourceNetwork}, false, err
	}
	select {
	case <-operations.release:
	case <-ctx.Done():
		return deviceport.DownloadedMedia{Source: deviceport.MediaSourceNetwork}, false, ctx.Err()
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	file, err := os.CreateTemp(staging, "acquisition-test-*")
	if err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	if _, err := file.Write([]byte("audio")); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	return deviceport.DownloadedMedia{Path: file.Name(), Source: deviceport.MediaSourceNetwork}, false, nil
}

func (*gatedMediaOperations) PrepareEpisode(_ context.Context, _ catalog.Episode, _ string, acquired deviceport.DownloadedMedia, _ deviceport.MediaProcessingReporter) (deviceport.DownloadedMedia, bool, error) {
	return acquired, false, nil
}

func (*gatedMediaOperations) NeedsNormalization(string, catalog.Episode) (bool, error) {
	return false, nil
}

func (*gatedMediaOperations) NormalizeMP3(context.Context, string, string, catalog.Episode) (bool, error) {
	return false, nil
}

type latencyMediaOperations struct {
	delay time.Duration
}

func (*latencyMediaOperations) MaxDownloadSize() int64 {
	return testMaxDownloadSize
}

func (*latencyMediaOperations) ReleaseCacheCandidate(catalog.Episode, deviceport.CachedMediaCandidate) {
}

func (*latencyMediaOperations) ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	return deviceport.CachedMediaCandidate{}, false, nil
}

func (operations *latencyMediaOperations) AcquireEpisode(ctx context.Context, _ *http.Client, _ catalog.Episode, staging string, _ *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	timer := time.NewTimer(operations.delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return deviceport.DownloadedMedia{}, false, ctx.Err()
	}
	file, err := os.CreateTemp(staging, "latency-test-*")
	if err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	if _, err := file.Write([]byte("audio")); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	return deviceport.DownloadedMedia{Path: file.Name(), Source: deviceport.MediaSourceNetwork}, false, nil
}

func (*latencyMediaOperations) PrepareEpisode(_ context.Context, _ catalog.Episode, _ string, acquired deviceport.DownloadedMedia, _ deviceport.MediaProcessingReporter) (deviceport.DownloadedMedia, bool, error) {
	return acquired, false, nil
}

func (*latencyMediaOperations) NeedsNormalization(string, catalog.Episode) (bool, error) {
	return false, nil
}

func (*latencyMediaOperations) NormalizeMP3(context.Context, string, string, catalog.Episode) (bool, error) {
	return false, nil
}

type orderedAcquisitionOperations struct {
	started chan string
	release map[string]chan struct{}
}

func (*orderedAcquisitionOperations) MaxDownloadSize() int64 {
	return testMaxDownloadSize
}

func (*orderedAcquisitionOperations) ReleaseCacheCandidate(catalog.Episode, deviceport.CachedMediaCandidate) {
}

func (*orderedAcquisitionOperations) ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	return deviceport.CachedMediaCandidate{}, false, nil
}

func (operations *orderedAcquisitionOperations) AcquireEpisode(ctx context.Context, _ *http.Client, episode catalog.Episode, staging string, _ *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	operations.started <- episode.GUID
	select {
	case <-operations.release[episode.GUID]:
	case <-ctx.Done():
		return deviceport.DownloadedMedia{}, false, ctx.Err()
	}
	file, err := os.CreateTemp(staging, "ordered-test-*")
	if err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	if _, err := file.Write([]byte("audio")); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	return deviceport.DownloadedMedia{Path: file.Name(), Source: deviceport.MediaSourceNetwork}, false, nil
}

func (*orderedAcquisitionOperations) PrepareEpisode(_ context.Context, _ catalog.Episode, _ string, acquired deviceport.DownloadedMedia, _ deviceport.MediaProcessingReporter) (deviceport.DownloadedMedia, bool, error) {
	return acquired, false, nil
}

func (*orderedAcquisitionOperations) NeedsNormalization(string, catalog.Episode) (bool, error) {
	return false, nil
}

func (*orderedAcquisitionOperations) NormalizeMP3(context.Context, string, string, catalog.Episode) (bool, error) {
	return false, nil
}

type recordingDeviceFiles struct {
	DeviceFiles
	plans []deviceport.FilePlan
}

func (files *recordingDeviceFiles) ApplyFilePlan(ctx context.Context, root string, plan deviceport.FilePlan, progress deviceport.FileProgressFunc) error {
	files.plans = append(files.plans, plan)
	return files.DeviceFiles.ApplyFilePlan(ctx, root, plan, progress)
}

type gatedProcessingMediaOperations struct {
	downloadStarted   chan catalog.Episode
	processingStarted chan catalog.Episode
	downloadRelease   map[string]chan struct{}
	processRelease    chan struct{}
	activeDownloads   atomic.Int32
	activeProcessing  atomic.Int32
	maximumProcessing atomic.Int32
}

func (*gatedProcessingMediaOperations) MaxDownloadSize() int64 {
	return testMaxDownloadSize
}

func (*gatedProcessingMediaOperations) ReleaseCacheCandidate(catalog.Episode, deviceport.CachedMediaCandidate) {
}

func newGatedProcessingMediaOperations(items []*episodePreparation) *gatedProcessingMediaOperations {
	operations := &gatedProcessingMediaOperations{
		downloadStarted:   make(chan catalog.Episode, len(items)),
		processingStarted: make(chan catalog.Episode, len(items)),
		downloadRelease:   make(map[string]chan struct{}, len(items)),
		processRelease:    make(chan struct{}),
	}
	for _, item := range items {
		operations.downloadRelease[item.episode.GUID] = make(chan struct{})
	}
	return operations
}

func (operations *gatedProcessingMediaOperations) releaseAll() {
	for _, release := range operations.downloadRelease {
		select {
		case <-release:
		default:
			close(release)
		}
	}
}

func (operations *gatedProcessingMediaOperations) ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	return deviceport.CachedMediaCandidate{}, false, nil
}

func (operations *gatedProcessingMediaOperations) AcquireEpisode(ctx context.Context, _ *http.Client, episode catalog.Episode, staging string, _ *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	operations.activeDownloads.Add(1)
	operations.downloadStarted <- episode
	select {
	case <-operations.downloadRelease[episode.GUID]:
		operations.activeDownloads.Add(-1)
	case <-ctx.Done():
		operations.activeDownloads.Add(-1)
		return deviceport.DownloadedMedia{Source: deviceport.MediaSourceNetwork}, false, ctx.Err()
	}
	file, err := os.CreateTemp(staging, "pipeline-test-*")
	if err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	if _, err := file.Write([]byte("video")); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return deviceport.DownloadedMedia{}, false, err
	}
	return deviceport.DownloadedMedia{Path: file.Name(), Source: deviceport.MediaSourceNetwork, VideoCandidate: true}, false, nil
}

func (operations *gatedProcessingMediaOperations) PrepareEpisode(ctx context.Context, _ catalog.Episode, _ string, acquired deviceport.DownloadedMedia, _ deviceport.MediaProcessingReporter) (deviceport.DownloadedMedia, bool, error) {
	active := operations.activeProcessing.Add(1)
	for maximum := operations.maximumProcessing.Load(); active > maximum; maximum = operations.maximumProcessing.Load() {
		if operations.maximumProcessing.CompareAndSwap(maximum, active) {
			break
		}
	}
	operations.processingStarted <- catalog.Episode{GUID: acquired.Path}
	select {
	case <-operations.processRelease:
		operations.activeProcessing.Add(-1)
		acquired.VideoCandidate = false
		return acquired, false, nil
	case <-ctx.Done():
		operations.activeProcessing.Add(-1)
		return acquired, false, ctx.Err()
	}
}

func (*gatedProcessingMediaOperations) NeedsNormalization(string, catalog.Episode) (bool, error) {
	return false, nil
}

func (*gatedProcessingMediaOperations) NormalizeMP3(context.Context, string, string, catalog.Episode) (bool, error) {
	return false, nil
}
