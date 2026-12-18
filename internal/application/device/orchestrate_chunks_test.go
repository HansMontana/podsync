package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestChunkedSyncContinuesAcrossEpisodeFailureAtChunkBoundary(t *testing.T) {
	const total = chunkEpisodeLimit + 1
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	operations := &classifiedMediaOperations{failGUID: fmt.Sprintf("episode-%d", chunkEpisodeLimit-1), failErr: errors.New("connection reset")}
	episodes := make([]catalog.Episode, total)
	var playlist strings.Builder
	var manifest strings.Builder
	playlist.WriteString("#EXTM3U\n")
	for index := range episodes {
		episodes[index] = catalog.Episode{FeedID: 1, GUID: fmt.Sprintf("episode-%d", index), Title: fmt.Sprintf("Episode %d", index), Enclosure: catalog.Enclosure{URL: fmt.Sprintf("https://example.com/episode-%d.ogg", index), Type: "audio/ogg"}}
		relative := resolver.RelativePathFor(episodes[index])
		playlist.WriteString("#EXTINF:0," + episodes[index].Title + "\n../" + relative + "\n")
		manifest.WriteString(relative + "\n")
	}
	playlistPath := "Playlists/test.m3u8"
	manifest.WriteString(playlistPath + "\n")
	playlists := []PlaylistFile{
		{Relative: playlistPath, Content: []byte(playlist.String())},
		{Relative: "Podsync/managed-files.txt", Content: []byte(manifest.String())},
	}

	result, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(
		context.Background(), &http.Client{}, staging, root, episodes, playlists, nil, nil, resolver,
		EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("chunked partial sync returned fatal error: %v", err)
	}
	if result.Selected != total || result.Prepared != total-1 || result.Skipped != 1 || result.Transferred != total-1 || len(result.Failures) != 1 {
		t.Fatalf("chunked sync result = %+v", result)
	}
	failedPath := resolver.RelativePathFor(episodes[chunkEpisodeLimit-1])
	lastPath := resolver.RelativePathFor(episodes[chunkEpisodeLimit])
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(lastPath))); err != nil {
		t.Fatalf("episode in later chunk was not transferred: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(failedPath))); !os.IsNotExist(err) {
		t.Fatalf("failed episode was transferred, error: %v", err)
	}
	finalManifest, err := os.ReadFile(filepath.Join(root, "Podsync/managed-files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(finalManifest), failedPath) || !strings.Contains(string(finalManifest), lastPath) {
		t.Fatalf("chunked partial manifest = %q", finalManifest)
	}
	pending, err := (devicefs.Layout{Root: root}).LoadPendingManagedPaths()
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending ownership after finalized partial sync = %v, error %v", pending, err)
	}
}

func TestHostStorageFailureRemainsFatal(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	episode := preparationEpisode("disk-full")
	operations := &classifiedMediaOperations{failGUID: episode.GUID, failErr: syscall.ENOSPC}
	result, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(
		context.Background(), &http.Client{}, staging, root, []catalog.Episode{episode}, nil, nil, nil, resolver,
		EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}, nil, nil, nil,
	)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("host storage failure = %v, want ENOSPC", err)
	}
	if result.Skipped != 0 {
		t.Fatalf("host storage failure was downgraded to an episode skip: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, "Podsync/managed-files.txt")); !os.IsNotExist(err) {
		t.Fatalf("fatal host storage failure finalized the manifest, error: %v", err)
	}
}

func TestEpisodePreparationChunksUsesEpisodeFallbackLimit(t *testing.T) {
	if chunkEpisodeLimit != 100 || chunkTargetBytes != 3<<30 {
		t.Fatalf("chunk defaults = %d episodes/%d bytes, want 100/%d", chunkEpisodeLimit, chunkTargetBytes, int64(3<<30))
	}
	episodes := make([]*episodePreparation, chunkEpisodeLimit+1)
	for i := range episodes {
		episodes[i] = &episodePreparation{
			episode: catalog.Episode{FeedID: 1, GUID: fmt.Sprintf("episode-%d", i), Enclosure: catalog.Enclosure{URL: "https://example.com/episode.mp3"}},
			action:  PreparationDownload,
		}
	}

	chunks := episodePreparationChunks(episodes, testMaxDownloadSize)
	if len(chunks) != 2 || len(chunks[0]) != chunkEpisodeLimit || len(chunks[1]) != 1 {
		t.Fatalf("got chunk sizes %v", []int{len(chunks[0]), len(chunks[1])})
	}
}

func TestEpisodePreparationChunksUsesExistingAndCachedMediaSizes(t *testing.T) {
	episodes := []*episodePreparation{
		{
			episode:      catalog.Episode{FeedID: 1, GUID: "repair", Enclosure: catalog.Enclosure{Length: 1}},
			action:       PreparationRepair,
			existingSize: chunkTargetBytes,
		},
		{
			episode:        catalog.Episode{FeedID: 1, GUID: "cached", Enclosure: catalog.Enclosure{Length: 1}},
			action:         PreparationCache,
			cacheCandidate: &deviceport.CachedMediaCandidate{Size: 2},
		},
	}
	chunks := episodePreparationChunks(episodes, testMaxDownloadSize)
	if len(chunks) != 2 || len(chunks[0]) != 1 || len(chunks[1]) != 1 {
		t.Fatalf("chunk sizes = %v, want one planned media item per chunk", []int{len(chunks[0]), len(chunks[1])})
	}
}

func TestEpisodePreparationChunksTrustsPlausiblePositiveEnclosureLengths(t *testing.T) {
	items := []*episodePreparation{
		{episode: catalog.Episode{Enclosure: catalog.Enclosure{Length: 3 << 30 / 2}}, action: PreparationDownload},
		{episode: catalog.Episode{Enclosure: catalog.Enclosure{Length: 3 << 30 / 2}}, action: PreparationDownload},
	}

	chunks := episodePreparationChunks(items, 3<<30)
	if len(chunks) != 1 || len(chunks[0]) != 2 {
		t.Fatalf("plausible enclosure lengths produced chunks %v, want both episodes together", chunkSizes(chunks))
	}
}

func TestEpisodePreparationChunksUsesDownloadLimitForMissingAndSuspiciousLengths(t *testing.T) {
	for _, test := range []struct {
		name   string
		length int64
	}{
		{name: "missing", length: 0},
		{name: "zero", length: 0},
		{name: "suspiciously small", length: minimumPlausibleEnclosureLength},
	} {
		t.Run(test.name, func(t *testing.T) {
			item := &episodePreparation{
				episode: catalog.Episode{Enclosure: catalog.Enclosure{Length: test.length}},
				action:  PreparationDownload,
			}
			if got := preparationEstimatedSize(item, chunkTargetBytes); got != chunkTargetBytes {
				t.Fatalf("estimated size = %d, want download limit %d", got, chunkTargetBytes)
			}
		})
	}

	item := &episodePreparation{
		episode: catalog.Episode{Enclosure: catalog.Enclosure{Length: minimumPlausibleEnclosureLength + 1}},
		action:  PreparationDownload,
	}
	if got := preparationEstimatedSize(item, chunkTargetBytes); got != minimumPlausibleEnclosureLength+1 {
		t.Fatalf("ordinary positive enclosure estimate = %d, want %d", got, minimumPlausibleEnclosureLength+1)
	}

	items := []*episodePreparation{
		{episode: catalog.Episode{Enclosure: catalog.Enclosure{Length: 0}}, action: PreparationDownload},
		{episode: catalog.Episode{Enclosure: catalog.Enclosure{Length: minimumPlausibleEnclosureLength}}, action: PreparationDownload},
		item,
	}
	chunks := episodePreparationChunks(items, chunkTargetBytes)
	if len(chunks) != 3 || len(chunks[0]) != 1 || len(chunks[1]) != 1 || len(chunks[2]) != 1 {
		t.Fatalf("missing/suspicious length chunks = %v, want conservative singleton chunks", chunkSizes(chunks))
	}
}

func TestEpisodePreparationChunksAllowsOversizedDownloadAsSingleton(t *testing.T) {
	maxDownloadSize := chunkTargetBytes + 1
	items := []*episodePreparation{
		{episode: catalog.Episode{Enclosure: catalog.Enclosure{Length: 0}}, action: PreparationDownload},
		{episode: catalog.Episode{Enclosure: catalog.Enclosure{Length: 0}}, action: PreparationDownload},
	}

	chunks := episodePreparationChunks(items, maxDownloadSize)
	if len(chunks) != 2 || len(chunks[0]) != 1 || len(chunks[1]) != 1 {
		t.Fatalf("oversized download chunks = %v, want two singleton chunks", chunkSizes(chunks))
	}
}

func TestChunkedSyncAllowsConfiguredDownloadAboveChunkBudget(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	episode := preparationEpisode("oversized-limit")
	episode.Enclosure.Length = 0
	operations := &classifiedMediaOperations{maxDownloadSize: chunkTargetBytes + 1}

	if err := Episodes(context.Background(), &http.Client{}, staging, root, []catalog.Episode{episode}, nil, nil, resolver, EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}); err != nil {
		t.Fatalf("sync rejected a download limit above the chunk budget: %v", err)
	}
	if len(operations.acquisitions) != 1 {
		t.Fatalf("acquisitions = %d, want the oversized episode to download", len(operations.acquisitions))
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(episode)))); err != nil {
		t.Fatalf("oversized-limit episode was not transferred: %v", err)
	}
}

func chunkSizes(chunks [][]*episodePreparation) []int {
	sizes := make([]int, len(chunks))
	for index := range chunks {
		sizes[index] = len(chunks[index])
	}
	return sizes
}

func TestPreparationProgressCountsEpisodesOnceAcrossBatches(t *testing.T) {
	resolver := media.Resolver{1: "podcast"}
	episodes := []catalog.Episode{
		{FeedID: 1, GUID: "one"},
		{FeedID: 1, GUID: "two"},
	}
	var reports [][2]int
	progress := newPreparationProgress(len(episodes), resolver, func(completed, total int, current catalog.Episode, reused bool) {
		reports = append(reports, [2]int{completed, total})
	})
	progress.Report(1, 1, episodes[0], false)
	progress.Report(1, 1, episodes[0], true)
	progress.Report(1, 1, episodes[1], true)
	if len(reports) != 2 || reports[0] != [2]int{1, 2} || reports[1] != [2]int{2, 2} {
		t.Fatalf("got progress reports %v", reports)
	}
}

func TestChunkedSyncResumesBeforeFinalization(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	root := t.TempDir()
	staging := t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	episodes := make([]catalog.Episode, chunkEpisodeLimit+1)
	var manifest strings.Builder
	for i := range episodes {
		episodes[i] = catalog.Episode{FeedID: 1, GUID: fmt.Sprintf("episode-%d", i), Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg"}}
		manifest.WriteString(resolver.RelativePathFor(episodes[i]))
		manifest.WriteByte('\n')
	}
	playlists := []PlaylistFile{{Relative: "Podsync/managed-files.txt", Content: []byte(manifest.String())}}

	ctx, cancel := context.WithCancel(context.Background())
	err := EpisodesWithResolverAndProgressAndWarningsWithOptions(ctx, server.Client(), staging, root, episodes, playlists, nil, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}, nil, func(progress FileProgress) {
		if progress.Phase == "copy" && progress.Started {
			cancel()
		}
	}, nil)
	if err == nil {
		t.Fatal("interrupted sync succeeded")
	}
	if _, err := os.Stat(filepath.Join(root, "Podsync/managed-files.txt")); !os.IsNotExist(err) {
		t.Fatalf("interrupted sync committed manifest, error: %v", err)
	}

	resumedEpisodes := episodes[:1]
	resumedManifest := resolver.RelativePathFor(resumedEpisodes[0]) + "\n"
	resumedPlaylists := []PlaylistFile{{Relative: "Podsync/managed-files.txt", Content: []byte(resumedManifest)}}
	managed, err := (devicefs.Layout{Root: root}).LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if err := EpisodesWithResolverAndProgressAndWarningsWithOptions(context.Background(), server.Client(), staging, root, resumedEpisodes, resumedPlaylists, managed, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}, nil, nil, nil); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "Podsync/managed-files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != resumedManifest {
		t.Fatalf("final manifest does not contain the resumed desired set")
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(episodes[1])))); !os.IsNotExist(err) {
		t.Fatalf("stale pending episode remains, error: %v", err)
	}
}

func TestSingleBatchInterruptionPreservesPendingOwnership(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	root := t.TempDir()
	staging := t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	episodeValue := catalog.Episode{FeedID: 1, GUID: "episode-1", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg"}}
	relative := resolver.RelativePathFor(episodeValue)
	playlists := []PlaylistFile{{Relative: "Podsync/managed-files.txt", Content: []byte(relative + "\n")}}
	ctx, cancel := context.WithCancel(context.Background())
	err := EpisodesWithResolverAndProgressAndWarningsWithOptions(ctx, server.Client(), staging, root, []catalog.Episode{episodeValue}, playlists, nil, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}, nil, func(progress FileProgress) {
		if progress.Phase == "copy" {
			cancel()
		}
	}, nil)
	if err == nil {
		t.Fatal("interrupted sync succeeded")
	}
	pending, err := (devicefs.Layout{Root: root}).LoadPendingManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("interrupted pre-publication sync left pending ownership %v", pending)
	}
	committed, err := (devicefs.Layout{Root: root}).LoadCommittedManagedPaths()
	if err != nil || containsPath(committed, relative) {
		t.Fatalf("interrupted pre-publication sync committed %v, error %v", committed, err)
	}

	secondEpisode := catalog.Episode{FeedID: 1, GUID: "episode-2", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg"}}
	secondRelative := resolver.RelativePathFor(secondEpisode)
	secondPlaylists := []PlaylistFile{{Relative: "Podsync/managed-files.txt", Content: []byte(secondRelative + "\n")}}
	secondContext, secondCancel := context.WithCancel(context.Background())
	secondErr := EpisodesWithResolverAndProgressAndWarningsWithOptions(secondContext, server.Client(), staging, root, []catalog.Episode{secondEpisode}, secondPlaylists, nil, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}, nil, func(progress FileProgress) {
		if progress.Phase == "copy" {
			secondCancel()
		}
	}, nil)
	if secondErr == nil {
		t.Fatal("second interrupted sync succeeded")
	}
	pending, err = (devicefs.Layout{Root: root}).LoadPendingManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("second pre-publication interruption left pending ownership %v", pending)
	}
	if err := EpisodesWithResolverAndProgressAndWarningsWithOptions(context.Background(), server.Client(), staging, root, []catalog.Episode{episodeValue}, playlists, nil, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}, nil, nil, nil); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	pending, err = (devicefs.Layout{Root: root}).LoadPendingManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending ownership remains after resume: %v", pending)
	}
}

func TestChunkedSyncRecoversAfterFinalizationInterruption(t *testing.T) {
	tests := []struct {
		name        string
		phase       string
		playlists   []PlaylistFile
		initialFile string
	}{
		{
			name:  "playlist",
			phase: "playlist",
			playlists: []PlaylistFile{
				{Relative: "Playlists/briefing.m3u8", Content: []byte("podcast episode\n")},
				{Relative: "Podsync/managed-files.txt", Content: nil},
			},
		},
		{
			name:        "deletion",
			phase:       "delete",
			initialFile: "Podcasts/stale/old.mp3\n",
			playlists:   []PlaylistFile{{Relative: "Podsync/managed-files.txt", Content: nil}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("audio"))
			}))
			defer server.Close()

			root := t.TempDir()
			staging := t.TempDir()
			resolver := media.Resolver{1: "podcast"}
			episodes := make([]catalog.Episode, chunkEpisodeLimit+1)
			var manifest strings.Builder
			for i := range episodes {
				episodes[i] = catalog.Episode{FeedID: 1, GUID: fmt.Sprintf("episode-%d", i), Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg"}}
				manifest.WriteString(resolver.RelativePathFor(episodes[i]))
				manifest.WriteByte('\n')
			}
			playlists := append([]PlaylistFile(nil), test.playlists...)
			playlists[len(playlists)-1].Content = []byte(manifest.String())

			if test.initialFile != "" {
				path := filepath.Join(root, filepath.FromSlash("Podcasts/stale/old.mp3"))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(root, "Podsync"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "Podsync/managed-files.txt"), []byte(test.initialFile), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			initialManaged := []string(nil)
			if test.initialFile != "" {
				initialManaged = []string{"Podcasts/stale/old.mp3"}
			}

			ctx, cancel := context.WithCancel(context.Background())
			filePlanCalls := 0
			finalFilePlanCalls := 0
			copyBatches := make(map[int]struct{})
			finalBatch := 0
			options := EpisodeSyncOptions{
				MediaOps: realMediaOperations(),
				Files:    realDeviceFiles(),
				BeforeFilePlan: func() error {
					filePlanCalls++
					return nil
				},
				BeforeFinalFilePlan: func() error {
					finalFilePlanCalls++
					return nil
				},
			}
			err := EpisodesWithResolverAndProgressAndWarningsWithOptions(ctx, server.Client(), staging, root, episodes, playlists, initialManaged, nil, resolver, options, nil, func(progress FileProgress) {
				if progress.Phase == "copy" {
					copyBatches[progress.Batch] = struct{}{}
				}
				if progress.Phase == test.phase {
					finalBatch = progress.Batch
					cancel()
				}
			}, nil)
			if err == nil {
				t.Fatal("interrupted finalization succeeded")
			}
			if filePlanCalls != 3 || finalFilePlanCalls != 1 {
				t.Fatalf("file plan hooks called %d/%d times, want 3 chunk/final and 1 final-only", filePlanCalls, finalFilePlanCalls)
			}
			if len(copyBatches) != 2 {
				t.Fatalf("copy progress batches = %v, want preparation batches 1 and 2", copyBatches)
			}
			if _, exists := copyBatches[1]; !exists {
				t.Fatalf("copy progress did not identify batch 1: %v", copyBatches)
			}
			if _, exists := copyBatches[2]; !exists {
				t.Fatalf("copy progress did not identify batch 2: %v", copyBatches)
			}
			if finalBatch != 0 {
				t.Fatalf("finalization progress batch = %d, want no media-preparation batch", finalBatch)
			}
			pending, err := (devicefs.Layout{Root: root}).LoadPendingManagedPaths()
			if err != nil {
				t.Fatal(err)
			}
			if len(pending) != 0 {
				t.Fatalf("finalization interruption created pending ownership: %v", pending)
			}
			committed, err := (devicefs.Layout{Root: root}).LoadCommittedManagedPaths()
			wantCommitted := len(episodes) + len(initialManaged)
			if err != nil || len(committed) != wantCommitted {
				t.Fatalf("checkpointed committed paths = %d, want %d; error %v", len(committed), wantCommitted, err)
			}

			managed, err := (devicefs.Layout{Root: root}).LoadManagedPaths()
			if err != nil {
				t.Fatal(err)
			}
			if err := EpisodesWithResolverAndProgressAndWarningsWithOptions(context.Background(), server.Client(), staging, root, episodes, playlists, managed, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}, nil, nil, nil); err != nil {
				t.Fatalf("resume failed: %v", err)
			}
			pending, err = (devicefs.Layout{Root: root}).LoadPendingManagedPaths()
			if err != nil {
				t.Fatal(err)
			}
			if len(pending) != 0 {
				t.Fatalf("pending ownership remains after resume: %v", pending)
			}
			if test.initialFile != "" {
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash("Podcasts/stale/old.mp3"))); !os.IsNotExist(err) {
					t.Fatalf("stale file remains after resume, error: %v", err)
				}
			}
		})
	}
}
