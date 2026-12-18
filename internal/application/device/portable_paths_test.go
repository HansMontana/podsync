package device

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestEpisodePathCollisionsAreRejectedBeforeAcquisition(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	resolver := collisionTestResolver{sameSourcePath: true}
	operations := &conversionTestOperations{}
	episodes := []catalog.Episode{portableTestEpisode("first"), portableTestEpisode("second")}

	_, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(
		context.Background(), &http.Client{}, staging, root, episodes, nil, nil, nil, resolver,
		EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}, nil, nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "same media destination") {
		t.Fatalf("sync error = %v, want globally known destination collision", err)
	}
	if got := operations.downloads.Load(); got != 0 {
		t.Fatalf("acquisitions before known collision rejection = %d, want 0", got)
	}
	if managed, loadErr := (devicefs.Layout{Root: root}).LoadPendingManagedPaths(); loadErr != nil || len(managed) != 0 {
		t.Fatalf("pending ownership after known collision = %v, error %v", managed, loadErr)
	}
}

func TestLateConversionCollisionStopsBeforeFinalReconciliation(t *testing.T) {
	const total = chunkEpisodeLimit + 1
	root, staging := t.TempDir(), t.TempDir()
	resolver := collisionTestResolver{sharedConverted: map[string]bool{"episode-0": true, fmt.Sprintf("episode-%d", total-1): true}}
	operations := &conversionTestOperations{}
	episodes := make([]catalog.Episode, total)
	for index := range episodes {
		episodes[index] = portableTestEpisode(fmt.Sprintf("episode-%d", index))
	}

	stalePath := "Podcasts/feed-1/stale.m4a"
	playlistPath := "Playlists/previous.m3u8"
	staleFile := filepath.Join(root, filepath.FromSlash(stalePath))
	playlistFile := filepath.Join(root, filepath.FromSlash(playlistPath))
	for _, file := range []string{staleFile, playlistFile} {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(staleFile, []byte("previous managed media"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(playlistFile, []byte("previous playlist"), 0o644); err != nil {
		t.Fatal(err)
	}
	managed := []string{stalePath, playlistPath}
	layout := devicefs.Layout{Root: root}
	if err := layout.SaveCommittedManagedPaths(managed); err != nil {
		t.Fatal(err)
	}
	playlists := []PlaylistFile{{Relative: playlistPath, Content: []byte("new playlist")}}

	_, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(
		context.Background(), &http.Client{}, staging, root, episodes, playlists, managed, nil, resolver,
		EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles()}, nil, nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "same media destination") {
		t.Fatalf("sync error = %v, want late conversion destination collision", err)
	}
	if got := operations.downloads.Load(); got != total {
		t.Fatalf("media acquisitions = %d, want %d before the later conversion output is known", got, total)
	}

	sharedPath := filepath.Join(root, "Podcasts", "feed-1", "shared.m4a")
	if content, readErr := os.ReadFile(sharedPath); readErr != nil || string(content) != "episode-0" {
		t.Fatalf("checkpointed first conversion = %q, read error %v; want first owner preserved", content, readErr)
	}
	if content, readErr := os.ReadFile(staleFile); readErr != nil || string(content) != "previous managed media" {
		t.Fatalf("stale managed media after collision = %q, read error %v", content, readErr)
	}
	if content, readErr := os.ReadFile(playlistFile); readErr != nil || string(content) != "previous playlist" {
		t.Fatalf("playlist after collision = %q, read error %v; final reconciliation must not run", content, readErr)
	}
	committed, loadErr := layout.LoadCommittedManagedPaths()
	if loadErr != nil || !containsPath(committed, "Podcasts/feed-1/shared.m4a") || !containsPath(committed, stalePath) {
		t.Fatalf("committed paths after late collision = %v, error %v", committed, loadErr)
	}
}

func TestSyntheticLegacyLongPathReuseHonorsSignatureAndUnsignedRules(t *testing.T) {
	episode := catalog.Episode{
		FeedID: 1, GUID: "legacy-long-episode", Title: strings.Repeat("界", 120),
		Enclosure: catalog.Enclosure{URL: "https://example.com/episode.mp3", Type: "audio/mpeg", Length: 100},
	}
	legacyPath := "Podcasts/feed-1/" + episode.Title + " - unknown-date -- " + media.IdentityHash(episode) + ".mp3"
	if len(legacyPath[strings.LastIndex(legacyPath, "/")+1:]) <= 255 {
		t.Fatal("fixture does not represent a legacy overlong component")
	}

	root := t.TempDir()
	physicalPath := filepath.Join(root, "mapped-legacy-media.mp3")
	if err := os.WriteFile(physicalPath, []byte("old MP3"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := &mappedLegacyPathFiles{DeviceFiles: realDeviceFiles(), relative: legacyPath, physical: physicalPath}
	owned := map[string]struct{}{legacyPath: {}}
	base := media.Resolver{1: "feed-1"}

	t.Run("unsigned exact source path", func(t *testing.T) {
		resolver := base.WithManagedPaths([]catalog.Episode{episode}, []string{legacyPath})
		relative := resolver.RelativePathFor(episode)
		if relative != legacyPath || resolver.SourcePathFor(episode) != legacyPath {
			t.Fatalf("resolved/source paths = %q/%q, want exact committed source path %q", relative, resolver.SourcePathFor(episode), legacyPath)
		}
		exists, _, err := inspectReusableFile(root, relative, resolver.SourcePathFor(episode), episode, nil, owned, files)
		if err != nil || !exists {
			t.Fatalf("unsigned exact legacy reuse = %t, %v; want reusable", exists, err)
		}
	})

	changed := episode
	changed.Title = "Corrected metadata"
	changedResolver := base.WithManagedPaths([]catalog.Episode{changed}, []string{legacyPath})
	if changedResolver.RelativePathFor(changed) != legacyPath || changedResolver.SourcePathFor(changed) == legacyPath {
		t.Fatalf("changed metadata paths = %q/%q, want committed media path but different unsigned source path", changedResolver.RelativePathFor(changed), changedResolver.SourcePathFor(changed))
	}
	t.Run("signed committed path", func(t *testing.T) {
		signatures := map[string]string{legacyPath: mediaSignature(changed)}
		exists, _, err := inspectReusableFile(root, legacyPath, changedResolver.SourcePathFor(changed), changed, signatures, owned, files)
		if err != nil || !exists {
			t.Fatalf("signed legacy reuse after metadata change = %t, %v; want matching delivery signature reuse", exists, err)
		}
	})
	t.Run("unsigned path after metadata change", func(t *testing.T) {
		exists, _, err := inspectReusableFile(root, legacyPath, changedResolver.SourcePathFor(changed), changed, nil, owned, files)
		if err != nil || exists {
			t.Fatalf("unsigned reuse after metadata change = %t, %v; want no reuse", exists, err)
		}
	})
}

func portableTestEpisode(guid string) catalog.Episode {
	return catalog.Episode{
		FeedID: 1, GUID: guid, Title: guid,
		Enclosure: catalog.Enclosure{URL: "https://example.com/" + guid + ".ogg", Type: "audio/ogg", Length: 2048},
	}
}

type collisionTestResolver struct {
	sameSourcePath  bool
	sharedConverted map[string]bool
}

func (resolver collisionTestResolver) RelativePathFor(episode catalog.Episode) string {
	if resolver.sameSourcePath {
		return "Podcasts/feed-1/colliding-source.ogg"
	}
	return "Podcasts/feed-1/source-" + episode.GUID + ".ogg"
}

func (resolver collisionTestResolver) SourcePathFor(episode catalog.Episode) string {
	return resolver.RelativePathFor(episode)
}

func (resolver collisionTestResolver) PathForExtension(episode catalog.Episode, extension string) (string, error) {
	if resolver.sharedConverted[episode.GUID] {
		return "Podcasts/feed-1/shared" + extension, nil
	}
	return strings.TrimSuffix(resolver.RelativePathFor(episode), filepath.Ext(resolver.RelativePathFor(episode))) + extension, nil
}

type conversionTestOperations struct {
	downloads atomic.Int32
}

type mappedLegacyPathFiles struct {
	DeviceFiles
	relative string
	physical string
}

func (files *mappedLegacyPathFiles) SafeDevicePath(root, relative string, allowMissing bool) (string, error) {
	if relative == files.relative {
		return files.physical, nil
	}
	return files.DeviceFiles.SafeDevicePath(root, relative, allowMissing)
}

func (*conversionTestOperations) MaxDownloadSize() int64 { return testMaxDownloadSize }

func (*conversionTestOperations) ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	return deviceport.CachedMediaCandidate{}, false, nil
}

func (*conversionTestOperations) ReleaseCacheCandidate(catalog.Episode, deviceport.CachedMediaCandidate) {
}

func (operations *conversionTestOperations) AcquireEpisode(_ context.Context, _ *http.Client, episode catalog.Episode, staging string, _ *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	operations.downloads.Add(1)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	file, err := os.CreateTemp(staging, "portable-media-*")
	if err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	if _, err := file.WriteString(episode.GUID); err != nil {
		_ = file.Close()
		return deviceport.DownloadedMedia{}, false, err
	}
	if err := file.Close(); err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	return deviceport.DownloadedMedia{Path: file.Name(), VideoCandidate: true, Source: deviceport.MediaSourceNetwork}, false, nil
}

func (*conversionTestOperations) PrepareEpisode(_ context.Context, _ catalog.Episode, _ string, acquired deviceport.DownloadedMedia, _ deviceport.MediaProcessingReporter) (deviceport.DownloadedMedia, bool, error) {
	acquired.Extension = ".m4a"
	acquired.VideoCandidate = false
	return acquired, false, nil
}

func (*conversionTestOperations) NeedsNormalization(string, catalog.Episode) (bool, error) {
	return false, nil
}

func (*conversionTestOperations) NormalizeMP3(context.Context, string, string, catalog.Episode) (bool, error) {
	return false, nil
}
