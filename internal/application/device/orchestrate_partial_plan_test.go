package device

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestPartialPlanFallbackPathsRetainPlaylistOwnershipAndSignatures(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	root := t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	episode := catalog.Episode{
		FeedID: 1,
		GUID:   "unavailable-episode",
		Title:  "Unavailable episode",
		Enclosure: catalog.Enclosure{
			URL:  server.URL,
			Type: "audio/ogg",
		},
	}
	currentPath := resolver.RelativePathFor(episode)
	onDevice := catalog.Episode{FeedID: 1, GUID: "on-device-episode", Title: "On-device episode"}
	onDevicePath := resolver.RelativePathFor(onDevice)
	fallback := catalog.Episode{FeedID: 1, GUID: "fallback-episode", Title: "Fallback episode"}
	fallbackPath := resolver.RelativePathFor(fallback)
	fallbackFile := filepath.Join(root, filepath.FromSlash(fallbackPath))
	if err := os.MkdirAll(filepath.Dir(fallbackFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fallbackFile, []byte("previous playable media"), 0o644); err != nil {
		t.Fatal(err)
	}
	onDeviceFile := filepath.Join(root, filepath.FromSlash(onDevicePath))
	if err := os.MkdirAll(filepath.Dir(onDeviceFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(onDeviceFile, []byte("current on-device media"), 0o644); err != nil {
		t.Fatal(err)
	}

	files := realDeviceFiles()
	const previousSignature = "previous-fallback-signature"
	if err := files.SaveMediaSignatures(root, map[string]string{fallbackPath: previousSignature}); err != nil {
		t.Fatal(err)
	}

	playlistPath := "Playlists/podcast.m3u8"
	playlistContent := []byte("#EXTM3U\n#EXTINF:60,Fallback episode\n../" + fallbackPath + "\n")
	playlistFile := filepath.Join(root, filepath.FromSlash(playlistPath))
	if err := os.MkdirAll(filepath.Dir(playlistFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(playlistFile, playlistContent, 0o644); err != nil {
		t.Fatal(err)
	}
	managed := []string{fallbackPath, onDevicePath, playlistPath}
	episodePaths := map[string]string{
		episode.IdentityKey():  currentPath,
		onDevice.IdentityKey(): onDevicePath,
	}
	callbackCalls := 0

	result, err := SyncEpisodes(
		context.Background(), server.Client(), t.TempDir(), root,
		[]catalog.Episode{episode, onDevice},
		[]PlaylistFile{
			{Relative: playlistPath, Content: []byte("#EXTM3U\n#EXTINF:0,Unavailable episode\n../" + currentPath + "\n")},
			{Relative: "Podsync/managed-files.txt", Content: []byte(currentPath + "\n" + playlistPath + "\n")},
		},
		managed, map[int64]string{1: "Podcast"}, resolver,
		EpisodeSyncOptions{
			MediaOps:      realMediaOperations(),
			Files:         files,
			EpisodePaths:  episodePaths,
			RetainedPaths: make(map[string]struct{}),
			PartialPlan: func(unavailable map[string]catalog.Episode, paths map[string]string, planned []PlaylistFile) (PartialPlanResult, error) {
				callbackCalls++
				if _, exists := unavailable[episode.IdentityKey()]; !exists {
					return PartialPlanResult{}, fmt.Errorf("unavailable episodes omit the failed episode")
				}
				if paths[onDevice.IdentityKey()] != onDevicePath {
					return PartialPlanResult{}, fmt.Errorf("episode path mapping = %v", paths)
				}
				updated := append([]PlaylistFile(nil), planned...)
				for index := range updated {
					if updated[index].Relative == playlistPath {
						updated[index].Content = playlistContent
					}
				}
				return PartialPlanResult{
					Playlists:     updated,
					FallbackPaths: []string{fallbackPath},
				}, nil
			},
		},
		nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("SyncEpisodes() error = %v", err)
	}
	if callbackCalls != 1 {
		t.Fatalf("partial-plan callback calls = %d, want 1", callbackCalls)
	}
	if result.Skipped != 1 {
		t.Fatalf("skipped episodes = %d, want 1", result.Skipped)
	}

	gotPlaylist, err := os.ReadFile(playlistFile)
	if err != nil || string(gotPlaylist) != string(playlistContent) {
		t.Fatalf("fallback playlist = %q, error %v", gotPlaylist, err)
	}
	committed, err := (devicefs.Layout{Root: root}).LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if !containsPath(committed, fallbackPath) {
		t.Fatalf("committed ownership omits fallback path %q: %v", fallbackPath, committed)
	}
	signatures, err := files.LoadMediaSignatures(root)
	if err != nil {
		t.Fatal(err)
	}
	if signatures[fallbackPath] != previousSignature {
		t.Fatalf("fallback signature = %q, want preserved %q", signatures[fallbackPath], previousSignature)
	}
	if _, err := os.Stat(fallbackFile); err != nil {
		t.Fatalf("fallback media was not retained: %v", err)
	}
}
