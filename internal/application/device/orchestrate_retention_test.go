package device

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestEpisodesDoesNotRetainMissingManagedPathForSkippedEpisode(t *testing.T) {
	for _, test := range []struct {
		name     string
		oldTitle string
		newTitle string
	}{
		{name: "same path", oldTitle: "Episode title", newTitle: "Episode title"},
		{name: "renamed episode", oldTitle: "Old episode title", newTitle: "Episode title"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "video/mp4")
				_, _ = w.Write([]byte("video"))
			}))
			defer server.Close()

			root := t.TempDir()
			resolver := media.Resolver{1: "podcast-1"}
			current := catalog.Episode{
				FeedID: 1,
				GUID:   "episode-guid",
				Title:  test.newTitle,
				Enclosure: catalog.Enclosure{
					URL:  server.URL + "/episode",
					Type: "audio/mpeg",
				},
			}
			old := current
			old.Title = test.oldTitle
			oldPath := resolver.RelativePathFor(old)
			currentPath := resolver.RelativePathFor(current)
			files := realDeviceFiles()
			if err := files.SaveMediaSignatures(root, map[string]string{oldPath: "previous-source-signature"}); err != nil {
				t.Fatal(err)
			}
			playlistPath := "Playlists/test.m3u8"
			playlists := []PlaylistFile{
				{
					Relative: playlistPath,
					Content:  []byte("#EXTM3U\n#EXTINF:0," + current.Title + "\n../" + currentPath + "\n"),
				},
				{
					Relative: "Podsync/managed-files.txt",
					Content:  []byte(currentPath + "\n" + playlistPath + "\n"),
				},
			}

			err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{current}, playlists, []string{oldPath, playlistPath}, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files})
			if err == nil || !strings.Contains(err.Error(), "selected episodes could not be prepared") {
				t.Fatalf("Episodes() error = %v, want partial unsupported-media result", err)
			}
			for _, path := range []string{oldPath, currentPath} {
				if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(path))); !os.IsNotExist(err) {
					t.Fatalf("skipped path %q exists or could not be inspected: %v", path, err)
				}
			}

			manifest, err := os.ReadFile(filepath.Join(root, "Podsync/managed-files.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if string(manifest) != playlistPath+"\n" {
				t.Fatalf("manifest = %q, want only playlist path", manifest)
			}
			signatures, err := files.LoadMediaSignatures(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(signatures) != 0 {
				t.Fatalf("signatures for missing skipped episode remain: %v", signatures)
			}
			if err := devicefs.VerifyManagedFiles(root, strings.Split(strings.TrimSpace(string(manifest)), "\n")); err != nil {
				t.Fatalf("final manifest contains an invalid managed path: %v", err)
			}

			playlist, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(playlistPath)))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(playlist), currentPath) || strings.Contains(string(playlist), oldPath) {
				t.Fatalf("playlist references skipped episode: %q", playlist)
			}
		})
	}
}

func TestEpisodesPreservesSourceSignatureForSkippedSamePathReplacement(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video"))
	}))
	defer server.Close()

	root := t.TempDir()
	resolver := media.Resolver{1: "podcast-1"}
	oldEpisode := catalog.Episode{FeedID: 1, GUID: "episode-guid", Title: "Episode title", Enclosure: catalog.Enclosure{URL: "https://example.com/old.mp3", Type: "audio/mpeg"}}
	current := oldEpisode
	current.Enclosure.URL = server.URL + "/episode"
	relative := resolver.RelativePathFor(current)
	destination := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("old audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := realDeviceFiles()
	oldSignature := mediaSignature(oldEpisode)
	if err := files.SaveMediaSignatures(root, map[string]string{relative: oldSignature}); err != nil {
		t.Fatal(err)
	}
	playlistPath := "Playlists/test.m3u8"
	playlists := []PlaylistFile{
		{Relative: playlistPath, Content: []byte("#EXTM3U\n#EXTINF:0," + current.Title + "\n../" + relative + "\n")},
		{Relative: "Podsync/managed-files.txt", Content: []byte(relative + "\n" + playlistPath + "\n")},
	}

	if err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{current}, playlists, []string{relative, playlistPath}, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files}); err == nil || !strings.Contains(err.Error(), "selected episodes could not be prepared") {
		t.Fatalf("Episodes() error = %v, want partial unsupported-media result", err)
	}
	if data, err := os.ReadFile(destination); err != nil || string(data) != "old audio" {
		t.Fatalf("old same-path media changed: data %q, error %v", data, err)
	}
	signatures, err := files.LoadMediaSignatures(root)
	if err != nil {
		t.Fatal(err)
	}
	if signatures[relative] != oldSignature || signatures[relative] == mediaSignature(current) {
		t.Fatalf("same-path signature = %q; want preserved old source signature %q", signatures[relative], oldSignature)
	}
	if err := devicefs.VerifyManagedFiles(root, []string{playlistPath, relative}); err != nil {
		t.Fatalf("retained file manifest is invalid: %v", err)
	}
}

func TestEpisodesRestoresPreservedPlaylistAfterPathReplacementFiltering(t *testing.T) {
	root := t.TempDir()
	oldPath := "Podcasts/news/previous.mp3"
	newPath := "Podcasts/news/replacement.m4a"
	playlistPath := "Playlists/Daily.m3u8"
	fullMediaPath := filepath.Join(root, filepath.FromSlash(oldPath))
	if err := os.MkdirAll(filepath.Dir(fullMediaPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullMediaPath, []byte("previous playable media"), 0o644); err != nil {
		t.Fatal(err)
	}
	previous := PlaylistFile{
		Relative: playlistPath,
		Content:  []byte("#EXTM3U\n#EXTINF:60,Previous episode\n../" + oldPath + "\n"),
	}
	playlists := []PlaylistFile{
		{Relative: playlistPath, Content: []byte("#EXTM3U\n#EXTINF:60,Current replacement\n../" + oldPath + "\n")},
		{Relative: "Podsync/managed-files.txt", Content: []byte(oldPath + "\n" + playlistPath + "\n")},
	}
	options := EpisodeSyncOptions{
		MediaOps:          realMediaOperations(),
		Files:             realDeviceFiles(),
		PathReplacements:  map[string]string{oldPath: newPath},
		PreservePaths:     []string{oldPath},
		PreservePlaylists: []PlaylistFile{previous},
	}
	if err := Episodes(context.Background(), http.DefaultClient, t.TempDir(), root, nil, playlists, []string{oldPath, playlistPath}, media.Resolver{1: "news"}, options); err != nil {
		t.Fatalf("Episodes() returned error: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(playlistPath)))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(previous.Content) {
		t.Fatalf("preserved playlist = %q, want %q", data, previous.Content)
	}
	if _, err := os.Stat(fullMediaPath); err != nil {
		t.Fatalf("previous managed media was not retained: %v", err)
	}
}

func TestChunkedEpisodesDoNotRetainMissingPathsForSkippedEpisodes(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/video" {
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("video"))
			return
		}
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	root := t.TempDir()
	resolver := media.Resolver{1: "podcast-1"}
	unsupported := map[int]struct{}{0: {}, chunkEpisodeLimit - 1: {}, chunkEpisodeLimit: {}}
	episodes := make([]catalog.Episode, chunkEpisodeLimit+1)
	playlistContent := strings.Builder{}
	playlistContent.WriteString("#EXTM3U\n")
	manifestContent := strings.Builder{}
	managed := make([]string, 0, len(episodes)+1)
	var retainedOldPath string
	for i := range episodes {
		url := server.URL + "/audio"
		if _, isUnsupported := unsupported[i]; isUnsupported {
			url = server.URL + "/video"
		}
		episodes[i] = catalog.Episode{
			FeedID: 1,
			GUID:   "episode-" + strconv.Itoa(i),
			Title:  "Episode " + strconv.Itoa(i),
			Enclosure: catalog.Enclosure{
				URL:  url,
				Type: "audio/ogg",
			},
		}
		relative := resolver.RelativePathFor(episodes[i])
		managedPath := relative
		if i == 0 {
			oldEpisode := episodes[i]
			oldEpisode.Title = "Old episode title"
			retainedOldPath = resolver.RelativePathFor(oldEpisode)
			managedPath = retainedOldPath
		}
		managed = append(managed, managedPath)
		manifestContent.WriteString(relative + "\n")
		playlistContent.WriteString("#EXTINF:0," + episodes[i].Title + "\n../" + relative + "\n")
	}
	oldDestination := filepath.Join(root, filepath.FromSlash(retainedOldPath))
	if err := os.MkdirAll(filepath.Dir(oldDestination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldDestination, []byte("old episode audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	playlistPath := "Playlists/test.m3u8"
	managed = append(managed, playlistPath)
	manifestContent.WriteString(playlistPath + "\n")
	playlists := []PlaylistFile{
		{Relative: playlistPath, Content: []byte(playlistContent.String())},
		{Relative: "Podsync/managed-files.txt", Content: []byte(manifestContent.String())},
	}

	err := EpisodesWithResolverAndProgressAndWarningsWithOptions(context.Background(), server.Client(), t.TempDir(), root, episodes, playlists, managed, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "selected episodes could not be prepared") {
		t.Fatalf("chunked Episodes() error = %v, want partial unsupported-media result", err)
	}

	manifest, err := os.ReadFile(filepath.Join(root, "Podsync/managed-files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	paths := strings.Split(strings.TrimSpace(string(manifest)), "\n")
	if want := len(episodes) - len(unsupported) + 2; len(paths) != want {
		t.Fatalf("managed paths = %d, want %d", len(paths), want)
	}
	playlist, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(playlistPath)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(manifest), retainedOldPath) {
		t.Fatalf("manifest does not retain prior existing episode %q", retainedOldPath)
	}
	if data, err := os.ReadFile(oldDestination); err != nil || string(data) != "old episode audio" {
		t.Fatalf("prior episode was not preserved: data %q, error %v", data, err)
	}
	for i := range episodes {
		relative := resolver.RelativePathFor(episodes[i])
		_, isUnsupported := unsupported[i]
		if isUnsupported {
			if strings.Contains(string(manifest), relative) || strings.Contains(string(playlist), relative) {
				t.Errorf("unsupported episode %q remains managed or listed in the playlist", relative)
			}
			if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(relative))); !os.IsNotExist(err) {
				t.Errorf("unsupported episode path %q exists or could not be inspected: %v", relative, err)
			}
		}
	}
	if err := devicefs.VerifyManagedFiles(root, paths); err != nil {
		t.Fatalf("final manifest contains an invalid managed path: %v", err)
	}
}

func TestEpisodesRejectsUnsafePreviouslyManagedPathForSkippedEpisode(t *testing.T) {
	for _, kind := range []string{"directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "video/mp4")
				_, _ = w.Write([]byte("video"))
			}))
			defer server.Close()

			root := t.TempDir()
			resolver := media.Resolver{1: "podcast-1"}
			current := catalog.Episode{
				FeedID: 1,
				GUID:   "episode-guid",
				Title:  "Episode title",
				Enclosure: catalog.Enclosure{
					URL:  server.URL + "/episode",
					Type: "audio/mpeg",
				},
			}
			relative := resolver.RelativePathFor(current)
			destination := filepath.Join(root, filepath.FromSlash(relative))
			if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "directory":
				if err := os.Mkdir(destination, 0o755); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				outside := filepath.Join(t.TempDir(), "outside.mp3")
				if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, destination); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}

			err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{current}, []PlaylistFile{{Relative: "Podsync/managed-files.txt", Content: []byte(relative + "\n")}}, []string{relative}, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()})
			if err == nil || !strings.Contains(err.Error(), "not a non-empty regular file") {
				t.Fatalf("Episodes() error = %v, want unsafe retained path error", err)
			}
			if _, err := os.Lstat(destination); err != nil {
				t.Fatalf("unsafe managed path was removed: %v", err)
			}
		})
	}
}

func TestManifestRemembersExtractedMediaPathAcrossSyncs(t *testing.T) {
	root := t.TempDir()
	resolverBase := media.Resolver{1: "feed-1"}
	episode := catalog.Episode{FeedID: 1, GUID: "episode-guid", Title: "Episode", Enclosure: catalog.Enclosure{URL: "https://example.com/episode", Type: "audio/mpeg"}}
	unmanaged := filepath.Join(root, "Music", "user.mp3")
	if err := os.MkdirAll(filepath.Dir(unmanaged), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unmanaged, []byte("user music"), 0o644); err != nil {
		t.Fatal(err)
	}
	sourcePath := resolverBase.SourcePathFor(episode)
	resolver := resolverBase.WithManagedPaths([]catalog.Episode{episode}, nil)
	playlistPath := "Playlists/test.m3u8"
	manifest := func(relative string) []PlaylistFile {
		return []PlaylistFile{
			{Relative: playlistPath, Content: []byte("#EXTM3U\n#EXTINF:0,Episode\n../" + relative + "\n")},
			{Relative: "Podsync/managed-files.txt", Content: []byte(relative + "\n" + playlistPath + "\n")},
		}
	}
	operations := &fixedM4AMediaOperations{}
	options := EpisodeSyncOptions{MediaOps: operations, Files: realDeviceFiles(), EpisodePaths: resolver.Paths}

	if err := Episodes(context.Background(), nil, t.TempDir(), root, []catalog.Episode{episode}, manifest(sourcePath), nil, resolver, options); err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if operations.downloads != 1 {
		t.Fatalf("downloads after initial extraction = %d, want 1", operations.downloads)
	}
	actualPath := strings.TrimSuffix(sourcePath, ".mp3") + ".m4a"
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(actualPath))); err != nil {
		t.Fatalf("extracted audio not installed at actual-format path: %v", err)
	}
	managed, err := (devicefs.Layout{Root: root}).LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if !containsPath(managed, actualPath) || containsPath(managed, sourcePath) {
		t.Fatalf("managed paths = %v, want m4a path %q and no mp3 path %q", managed, actualPath, sourcePath)
	}
	playlist, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(playlistPath)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(playlist), actualPath) || strings.Contains(string(playlist), sourcePath) {
		t.Fatalf("playlist does not reference extracted format: %q", playlist)
	}
	if err := devicefs.VerifyManagedFiles(root, managed); err != nil {
		t.Fatalf("verify extracted file manifest: %v", err)
	}

	reopenedResolver := resolverBase.WithManagedPaths([]catalog.Episode{episode}, managed)
	if got := reopenedResolver.RelativePathFor(episode); got != actualPath {
		t.Fatalf("reopened resolver path = %q, want %q", got, actualPath)
	}
	options.EpisodePaths = reopenedResolver.Paths
	if err := Episodes(context.Background(), nil, t.TempDir(), root, []catalog.Episode{episode}, manifest(actualPath), managed, reopenedResolver, options); err != nil {
		t.Fatalf("second sync without extraction work failed: %v", err)
	}
	if operations.downloads != 1 {
		t.Fatalf("second sync redownloaded extracted media; download count = %d", operations.downloads)
	}
	managed, err = (devicefs.Layout{Root: root}).LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if err := Episodes(context.Background(), nil, t.TempDir(), root, nil, []PlaylistFile{{Relative: "Podsync/managed-files.txt"}}, managed, reopenedResolver, options); err != nil {
		t.Fatalf("sync reconciliation failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(actualPath))); !os.IsNotExist(err) {
		t.Fatalf("obsolete feed-1 media remains after reconciliation, error: %v", err)
	}
	if data, err := os.ReadFile(unmanaged); err != nil || string(data) != "user music" {
		t.Fatalf("unmanaged music after feed-1 reconciliation = %q, error %v", data, err)
	}
}

type fixedM4AMediaOperations struct {
	downloads int
}

func (*fixedM4AMediaOperations) MaxDownloadSize() int64 {
	return testMaxDownloadSize
}

func (*fixedM4AMediaOperations) ReleaseCacheCandidate(catalog.Episode, deviceport.CachedMediaCandidate) {
}

func (*fixedM4AMediaOperations) ProbeCache(context.Context, catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	return deviceport.CachedMediaCandidate{}, false, nil
}

func (operations *fixedM4AMediaOperations) AcquireEpisode(ctx context.Context, client *http.Client, episode catalog.Episode, staging string, _ *deviceport.CachedMediaCandidate, _ deviceport.MediaAcquisitionReporter) (deviceport.DownloadedMedia, bool, error) {
	return operations.DownloadEpisode(ctx, client, episode, staging)
}

func (operations *fixedM4AMediaOperations) DownloadEpisode(_ context.Context, _ *http.Client, _ catalog.Episode, staging string) (deviceport.DownloadedMedia, bool, error) {
	operations.downloads++
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	path := filepath.Join(staging, "episode.m4a")
	if err := os.WriteFile(path, []byte("audio"), 0o644); err != nil {
		return deviceport.DownloadedMedia{}, false, err
	}
	return deviceport.DownloadedMedia{Path: path, Extension: ".m4a"}, false, nil
}

func (*fixedM4AMediaOperations) NeedsNormalization(string, catalog.Episode) (bool, error) {
	return false, fmt.Errorf("metadata inspection must not run for m4a")
}

func (*fixedM4AMediaOperations) PrepareEpisode(_ context.Context, _ catalog.Episode, _ string, acquired deviceport.DownloadedMedia, _ deviceport.MediaProcessingReporter) (deviceport.DownloadedMedia, bool, error) {
	return acquired, false, nil
}

func (*fixedM4AMediaOperations) NormalizeMP3(context.Context, string, string, catalog.Episode) (bool, error) {
	return false, fmt.Errorf("MP3 normalization must not run for m4a")
}

func containsPath(paths []string, wanted string) bool {
	for _, current := range paths {
		if current == wanted {
			return true
		}
	}
	return false
}
