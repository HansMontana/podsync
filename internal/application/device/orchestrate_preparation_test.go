package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestSelectedEpisodeComparisonCompletesBeforeMediaAcquisition(t *testing.T) {
	const total = chunkEpisodeLimit + 1
	root, staging := t.TempDir(), t.TempDir()
	checks := 0
	firstAcquisitionChecks := -1
	cacheProbes := 0
	firstAcquisitionProbes := -1
	files := &countedDeviceChecks{DeviceFiles: realDeviceFiles(), checks: &checks}
	var events []PreparationEvent
	operations := orderedMediaOperations{
		onProbe: func() { cacheProbes++ },
		onDownload: func() {
			if firstAcquisitionChecks < 0 {
				firstAcquisitionChecks = checks
				firstAcquisitionProbes = cacheProbes
			}
		},
	}
	resolver := media.Resolver{1: "podcast"}
	episodes := make([]catalog.Episode, total)
	for i := range episodes {
		episodes[i] = catalog.Episode{
			FeedID: 1,
			GUID:   fmt.Sprintf("episode-%d", i),
			Enclosure: catalog.Enclosure{
				URL:  fmt.Sprintf("https://example.com/episode-%d.ogg", i),
				Type: "audio/ogg",
			},
		}
	}

	err := EpisodesWithResolverAndProgressAndWarningsWithOptions(
		context.Background(), &http.Client{}, staging, root, episodes, nil, nil, nil, resolver,
		EpisodeSyncOptions{
			MediaOps: operations,
			Files:    files,
			ReportPreparation: func(event PreparationEvent) {
				events = append(events, event)
			},
		}, nil, nil, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if firstAcquisitionChecks != total {
		t.Fatalf("device availability checks before first media acquisition = %d, want all %d selected episodes", firstAcquisitionChecks, total)
	}
	if firstAcquisitionProbes != total {
		t.Fatalf("cache probes before first media acquisition = %d, want all %d selected episodes", firstAcquisitionProbes, total)
	}
	lastComparison, comparedAt, firstAcquiredAt := [2]int{}, -1, -1
	for i, event := range events {
		if event.Stage == PreparationComparing {
			lastComparison = [2]int{event.Completed, event.Total}
		}
		if event.Stage == PreparationCompared {
			comparedAt = i
		}
		if event.Stage == PreparationAcquired && firstAcquiredAt < 0 {
			firstAcquiredAt = i
		}
	}
	if lastComparison != [2]int{total, total} || comparedAt < 0 || firstAcquiredAt <= comparedAt {
		t.Fatalf("comparison final progress=%v, summary index=%d, first acquisition index=%d", lastComparison, comparedAt, firstAcquiredAt)
	}
}

func TestComparisonSummaryPrecedesAcquisitionAndTracksActualSources(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	deviceEpisode := preparationEpisode("device")
	devicePath := filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(deviceEpisode)))
	if err := os.MkdirAll(filepath.Dir(devicePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(devicePath, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	cacheEpisode := preparationEpisode("cached")
	downloadEpisode := preparationEpisode("download")
	operations := &classifiedMediaOperations{cacheGUID: "cached"}
	var events []PreparationEvent

	err := EpisodesWithResolverAndProgressAndWarningsWithOptions(
		context.Background(), &http.Client{}, staging, root,
		[]catalog.Episode{deviceEpisode, cacheEpisode, downloadEpisode}, nil, nil, nil, resolver,
		EpisodeSyncOptions{
			MediaOps: operations,
			Files:    realDeviceFiles(),
			ReportPreparation: func(event PreparationEvent) {
				events = append(events, event)
			},
		}, nil, nil, nil,
	)
	if err != nil {
		t.Fatal(err)
	}

	comparedAt, firstAcquisitionAt := -1, -1
	var summary PreparationSummary
	var acquired []deviceport.MediaSource
	for i, event := range events {
		if event.Stage == PreparationCompared {
			comparedAt = i
			summary = event.Summary
		}
		if event.Stage == PreparationAcquired {
			if firstAcquisitionAt < 0 {
				firstAcquisitionAt = i
			}
			acquired = append(acquired, event.Source)
		}
	}
	if comparedAt < 0 || firstAcquisitionAt < 0 || comparedAt > firstAcquisitionAt {
		t.Fatalf("comparison summary event %d, first acquisition event %d; want comparison first", comparedAt, firstAcquisitionAt)
	}
	if summary != (PreparationSummary{OnDevice: 1, CacheCandidates: 1, DownloadsNeeded: 1}) {
		t.Fatalf("comparison summary = %+v", summary)
	}
	if len(operations.probes) != 2 || operations.probes[0] != "cached" || operations.probes[1] != "download" {
		t.Fatalf("cache probes = %v; want missing-device episodes only, in selection order", operations.probes)
	}
	if len(acquired) != 2 || acquired[0] != deviceport.MediaSourceCache || acquired[1] != deviceport.MediaSourceNetwork {
		t.Fatalf("acquisition sources = %v, want cache then network", acquired)
	}
}

func TestRevalidatesPreviouslyReusableEpisodesAfterChunkedAcquisition(t *testing.T) {
	const missingCount = chunkEpisodeLimit + 1
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	deviceEpisode := preparationEpisode("device")
	devicePath := filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(deviceEpisode)))
	if err := os.MkdirAll(filepath.Dir(devicePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(devicePath, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	checks, probes, downloads, lateProbes := 0, 0, 0, 0
	files := &countedDeviceChecks{DeviceFiles: realDeviceFiles(), checks: &checks}
	operations := orderedMediaOperations{
		probeErr: errors.New("synthetic cache probe failure"),
		onProbe: func() {
			probes++
			if downloads > 0 {
				lateProbes++
			}
		},
		onDownload: func() {
			downloads++
			if downloads == 1 {
				if err := os.Remove(devicePath); err != nil {
					t.Errorf("remove reusable file during acquisition: %v", err)
				}
			}
		},
	}
	var events []PreparationEvent
	episodes := make([]catalog.Episode, 0, missingCount+1)
	episodes = append(episodes, deviceEpisode)
	for i := 0; i < missingCount; i++ {
		episodes = append(episodes, preparationEpisode(fmt.Sprintf("missing-%d", i)))
	}

	err := EpisodesWithResolverAndProgressAndWarningsWithOptions(
		context.Background(), &http.Client{}, staging, root, episodes, nil, nil, nil, resolver,
		EpisodeSyncOptions{
			MediaOps: operations,
			Files:    files,
			ReportPreparation: func(event PreparationEvent) {
				events = append(events, event)
			},
		}, nil, nil, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if downloads != missingCount+1 {
		t.Fatalf("source acquisitions = %d, want %d including the device file removed during preparation", downloads, missingCount+1)
	}
	if probes != missingCount+1 || lateProbes != 1 {
		t.Fatalf("cache probes = %d (%d during revalidation), want %d planned and one late replacement probe", probes, lateProbes, missingCount)
	}
	if _, err := os.Stat(devicePath); err != nil {
		t.Fatalf("removed reusable episode was not reacquired before finalization: %v", err)
	}
	for _, event := range events {
		if event.Stage == PreparationReclassified && event.Episode.GUID == "device" && event.Action == PreparationDownload {
			return
		}
	}
	t.Fatal("late cache probe failure did not report the replacement download action")
}

func TestRevalidatesDeviceReuseWhenNoPreparationChunksExist(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	episode := preparationEpisode("device")
	devicePath := filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(episode)))
	if err := os.MkdirAll(filepath.Dir(devicePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(devicePath, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	operations := &classifiedMediaOperations{}

	err := EpisodesWithResolverAndProgressAndWarningsWithOptions(
		context.Background(), &http.Client{}, staging, root, []catalog.Episode{episode}, nil, nil, nil, resolver,
		EpisodeSyncOptions{
			MediaOps: operations,
			Files:    realDeviceFiles(),
			ReportPreparation: func(event PreparationEvent) {
				if event.Stage == PreparationCompared {
					if err := os.Remove(devicePath); err != nil {
						t.Errorf("remove reusable file after comparison: %v", err)
					}
				}
			},
		}, nil, nil, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(operations.acquisitions) != 1 || operations.acquisitions[0] != deviceport.MediaSourceNetwork {
		t.Fatalf("acquisitions = %v, want one network reacquisition", operations.acquisitions)
	}
	if _, err := os.Stat(devicePath); err != nil {
		t.Fatalf("episode removed after comparison was not restored: %v", err)
	}
}

func TestCacheCandidatesAreRetrievedBeforeNewDownloads(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	operations := &classifiedMediaOperations{cacheGUID: "cached"}
	episodes := []catalog.Episode{preparationEpisode("download"), preparationEpisode("cached")}
	if err := Episodes(context.Background(), &http.Client{}, staging, root, episodes, nil, nil, resolver, EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}); err != nil {
		t.Fatal(err)
	}
	if len(operations.acquisitions) != 2 || operations.acquisitions[0] != deviceport.MediaSourceCache || operations.acquisitions[1] != deviceport.MediaSourceNetwork {
		t.Fatalf("acquisition order = %v, want cached media before new downloads", operations.acquisitions)
	}
}

func TestNewMediaMetadataFailureSkipsOnlyAffectedEpisode(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	failed := preparationEpisode("metadata-failure")
	failed.Title = "Bad metadata"
	failed.Enclosure.Type = "audio/mpeg"
	successful := preparationEpisode("good-media")
	operations := &classifiedMediaOperations{normalizeErrGUID: failed.GUID, normalizeErr: errors.New("malformed ID3 tag")}
	result, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(
		context.Background(), &http.Client{}, staging, root, []catalog.Episode{failed, successful}, nil, nil, nil, resolver,
		EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("metadata-local failure stopped unrelated media: %v", err)
	}
	if result.Prepared != 1 || result.Skipped != 1 || len(result.Failures) != 1 || !strings.Contains(result.Failures[0].Err.Error(), "malformed ID3") {
		t.Fatalf("metadata failure result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(successful)))); err != nil {
		t.Fatalf("unrelated episode was not transferred: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(failed)))); !os.IsNotExist(err) {
		t.Fatalf("media with failed normalization was installed: %v", err)
	}
	entries, err := os.ReadDir(staging)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging files after skipped metadata failure = %v, error %v", entries, err)
	}
}

func TestMediaConversionFailureSkipsOnlyAffectedEpisode(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	failed := preparationEpisode("conversion-failure")
	successful := preparationEpisode("conversion-success")
	operations := &classifiedMediaOperations{failGUID: failed.GUID, failErr: errors.New("ffmpeg conversion failed")}
	result, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(
		context.Background(), &http.Client{}, staging, root, []catalog.Episode{failed, successful}, nil, nil, nil, resolver,
		EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("episode conversion failure stopped unrelated media: %v", err)
	}
	if result.Prepared != 1 || result.Skipped != 1 || len(result.Failures) != 1 || !strings.Contains(result.Failures[0].Err.Error(), "ffmpeg conversion failed") {
		t.Fatalf("conversion failure result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(successful)))); err != nil {
		t.Fatalf("episode after failed conversion was not transferred: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(failed)))); !os.IsNotExist(err) {
		t.Fatalf("media with failed conversion was installed: %v", err)
	}
}

func TestExistingMediaRemainsWhenMetadataRepairFails(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	existing := preparationEpisode("repair-failure")
	existing.Title = "Existing media"
	existing.Enclosure.Type = "audio/mpeg"
	existingPath := resolver.RelativePathFor(existing)
	destination := filepath.Join(root, filepath.FromSlash(existingPath))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("old playable audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	successful := preparationEpisode("download-after-repair-failure")
	playlist := PlaylistFile{Relative: "Playlists/test.m3u8", Content: []byte("#EXTM3U\n#EXTINF:0,Existing media\n../" + existingPath + "\n")}
	manifest := PlaylistFile{Relative: "Podsync/managed-files.txt", Content: []byte(existingPath + "\nPlaylists/test.m3u8\n")}
	operations := &classifiedMediaOperations{
		needsNormalizeGUID: existing.GUID,
		normalizeErrGUID:   existing.GUID,
		normalizeErr:       errors.New("repair failed"),
	}
	result, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(
		context.Background(), &http.Client{}, staging, root, []catalog.Episode{existing, successful},
		[]PlaylistFile{playlist, manifest}, []string{existingPath, playlist.Relative}, nil, resolver,
		EpisodeSyncOptions{VerifyMedia: true, MediaOps: operations, Files: realDeviceFiles()}, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("repair failure stopped unrelated download: %v", err)
	}
	if result.Prepared != 1 || result.Skipped != 1 || result.Preserved != 1 || len(result.Failures) != 1 || !result.Failures[0].Preserved {
		t.Fatalf("repair failure result = %+v", result)
	}
	if data, err := os.ReadFile(destination); err != nil || string(data) != "old playable audio" {
		t.Fatalf("existing media was not preserved: %q, error %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(successful)))); err != nil {
		t.Fatalf("unrelated episode was not transferred: %v", err)
	}
	playlistData, err := os.ReadFile(filepath.Join(root, "Playlists/test.m3u8"))
	if err != nil || !strings.Contains(string(playlistData), existingPath) {
		t.Fatalf("playlist lost preserved media: %q, error %v", playlistData, err)
	}
}

type countedDeviceChecks struct {
	DeviceFiles
	checks *int
}

func (files *countedDeviceChecks) SafeDevicePath(root, relative string, allowMissing bool) (string, error) {
	if strings.HasPrefix(filepath.ToSlash(relative), "Podcasts/") {
		(*files.checks)++
	}
	return files.DeviceFiles.SafeDevicePath(root, relative, allowMissing)
}

type orderedMediaOperations struct {
	onProbe    func()
	onDownload func()
	probeErr   error
}

type classifiedMediaOperations struct {
	cacheGUID          string
	failGUID           string
	failErr            error
	normalizeErrGUID   string
	normalizeErr       error
	needsNormalizeGUID string
	probes             []string
	acquisitions       []deviceport.MediaSource
}

func (operations *classifiedMediaOperations) ProbeCache(_ context.Context, episode catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	operations.probes = append(operations.probes, episode.GUID)
	if episode.GUID == operations.cacheGUID {
		return deviceport.CachedMediaCandidate{Size: 5, Token: "candidate"}, true, nil
	}
	return deviceport.CachedMediaCandidate{}, false, nil
}

func (operations *classifiedMediaOperations) AcquireEpisode(_ context.Context, _ *http.Client, episode catalog.Episode, staging string, candidate *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	if episode.GUID == operations.failGUID && operations.failErr != nil {
		return deviceport.DownloadedMedia{Source: deviceport.MediaSourceNetwork}, false, operations.failErr
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	file, err := os.CreateTemp(staging, "episode-*")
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
	source := deviceport.MediaSourceNetwork
	if candidate != nil {
		source = deviceport.MediaSourceCache
	}
	operations.acquisitions = append(operations.acquisitions, source)
	return deviceport.DownloadedMedia{Path: file.Name(), Source: source}, false, nil
}

func (operations *classifiedMediaOperations) NeedsNormalization(_ string, episode catalog.Episode) (bool, error) {
	return episode.GUID == operations.needsNormalizeGUID, nil
}

func (operations *classifiedMediaOperations) PrepareEpisode(_ context.Context, _ catalog.Episode, _ string, acquired deviceport.DownloadedMedia) (deviceport.DownloadedMedia, bool, error) {
	return acquired, false, nil
}

func (operations *classifiedMediaOperations) NormalizeMP3(_ context.Context, _ string, _ string, episode catalog.Episode) (bool, error) {
	if episode.GUID == operations.normalizeErrGUID && operations.normalizeErr != nil {
		return false, operations.normalizeErr
	}
	return false, nil
}

func preparationEpisode(guid string) catalog.Episode {
	return catalog.Episode{
		FeedID: 1,
		GUID:   guid,
		Title:  guid,
		Enclosure: catalog.Enclosure{
			URL:    "https://example.com/" + guid + ".ogg",
			Type:   "audio/ogg",
			Length: 5,
		},
	}
}

func (operations orderedMediaOperations) ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	if operations.onProbe != nil {
		operations.onProbe()
	}
	return deviceport.CachedMediaCandidate{}, false, operations.probeErr
}

func (operations orderedMediaOperations) AcquireEpisode(ctx context.Context, client *http.Client, episode catalog.Episode, staging string, _ *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	return operations.DownloadEpisode(ctx, client, episode, staging)
}

func (operations orderedMediaOperations) DownloadEpisode(_ context.Context, _ *http.Client, _ catalog.Episode, staging string) (deviceport.DownloadedMedia, bool, error) {
	if operations.onDownload != nil {
		operations.onDownload()
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	file, err := os.CreateTemp(staging, "episode-*")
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
	return deviceport.DownloadedMedia{Path: file.Name()}, false, nil
}

func (orderedMediaOperations) NeedsNormalization(string, catalog.Episode) (bool, error) {
	return false, nil
}
func (orderedMediaOperations) PrepareEpisode(_ context.Context, _ catalog.Episode, _ string, acquired deviceport.DownloadedMedia) (deviceport.DownloadedMedia, bool, error) {
	return acquired, false, nil
}

func (orderedMediaOperations) NormalizeMP3(context.Context, string, string, catalog.Episode) (bool, error) {
	return false, nil
}
