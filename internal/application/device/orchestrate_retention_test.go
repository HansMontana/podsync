package device

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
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

			err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{current}, playlists, []string{oldPath, playlistPath}, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()})
			if err != nil {
				t.Fatalf("Episodes() returned error: %v", err)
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
	if err != nil {
		t.Fatalf("chunked Episodes() returned error: %v", err)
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
