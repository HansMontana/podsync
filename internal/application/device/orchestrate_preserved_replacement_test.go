package device

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestEpisodesKeepsPendingAndCommittedOwnershipForPreservedPathReplacement(t *testing.T) {
	root := t.TempDir()
	baseResolver := media.Resolver{1: "news"}
	current := catalog.Episode{
		FeedID: 1,
		GUID:   "episode-guid",
		Title:  "Current episode",
		Enclosure: catalog.Enclosure{
			URL:  "https://example.com/current.mp3",
			Type: "audio/mpeg",
		},
	}
	previousEpisode := current
	previousEpisode.Enclosure.URL = "https://example.com/previous.mp3"
	oldPath := baseResolver.RelativePathFor(current)
	newPath := strings.TrimSuffix(oldPath, filepath.Ext(oldPath)) + ".m4a"
	oldFile := filepath.Join(root, filepath.FromSlash(oldPath))
	if err := os.MkdirAll(filepath.Dir(oldFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldFile, []byte("previous playable media"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := realDeviceFiles()
	previousSignature := mediaSignature(previousEpisode)
	if err := files.SaveMediaSignatures(root, map[string]string{oldPath: previousSignature}); err != nil {
		t.Fatal(err)
	}
	playlistPath := "Playlists/Daily.m3u8"
	previousPlaylist := PlaylistFile{
		Relative: playlistPath,
		Content:  []byte("#EXTM3U\n#EXTINF:60,Previous episode\n../" + oldPath + "\n"),
	}
	playlists := []PlaylistFile{
		{Relative: playlistPath, Content: []byte("#EXTM3U\n#EXTINF:0,Current episode\n../" + oldPath + "\n")},
		{Relative: "Podsync/managed-files.txt", Content: []byte(oldPath + "\n" + playlistPath + "\n")},
	}
	managedResolver := baseResolver.WithManagedPaths([]catalog.Episode{current}, []string{oldPath})
	options := EpisodeSyncOptions{
		MediaOps:          &fixedM4AMediaOperations{},
		Files:             files,
		EpisodePaths:      managedResolver.Paths,
		RetainedPaths:     map[string]struct{}{oldPath: {}},
		PreservePaths:     []string{oldPath},
		PreservePlaylists: []PlaylistFile{previousPlaylist},
	}
	beforeFinalFilePlan := false
	options.BeforeFinalFilePlan = func() error {
		committed, err := (devicefs.Layout{Root: root}).LoadCommittedManagedPaths()
		if err != nil {
			return err
		}
		if !containsPath(committed, oldPath) || !containsPath(committed, newPath) {
			return fmt.Errorf("committed ownership = %v, want both %q and %q", committed, oldPath, newPath)
		}
		if pathCount(committed, oldPath) != 1 || pathCount(committed, newPath) != 1 {
			return fmt.Errorf("committed ownership contains duplicate replacement paths: %v", committed)
		}
		beforeFinalFilePlan = true
		return nil
	}

	if err := Episodes(context.Background(), nil, t.TempDir(), root, []catalog.Episode{current}, playlists, []string{oldPath, playlistPath}, managedResolver, options); err != nil {
		t.Fatalf("Episodes() returned error: %v", err)
	}
	if !beforeFinalFilePlan {
		t.Fatal("final file plan did not verify pending ownership")
	}
	if data, err := os.ReadFile(oldFile); err != nil || string(data) != "previous playable media" {
		t.Fatalf("preserved original media = %q, error %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(newPath))); err != nil || string(data) != "audio" {
		t.Fatalf("replacement media = %q, error %v", data, err)
	}
	manifest, err := os.ReadFile(filepath.Join(root, "Podsync/managed-files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if pathCount(strings.Split(strings.TrimSpace(string(manifest)), "\n"), oldPath) != 1 || pathCount(strings.Split(strings.TrimSpace(string(manifest)), "\n"), newPath) != 1 {
		t.Fatalf("committed ownership = %q, want original and replacement exactly once", manifest)
	}
	signatures, err := options.Files.LoadMediaSignatures(root)
	if err != nil {
		t.Fatal(err)
	}
	if signatures[oldPath] != previousSignature || signatures[newPath] != mediaSignature(current) {
		t.Fatalf("signatures = %v, want prior original and current replacement signatures", signatures)
	}
	pending, err := (devicefs.Layout{Root: root}).LoadPendingManagedPaths()
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending ownership after commit = %v, error %v", pending, err)
	}
	playlist, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(playlistPath)))
	if err != nil || string(playlist) != string(previousPlaylist.Content) {
		t.Fatalf("preserved playlist = %q, error %v", playlist, err)
	}
}

func pathCount(paths []string, wanted string) int {
	count := 0
	for _, current := range paths {
		if current == wanted {
			count++
		}
	}
	return count
}
