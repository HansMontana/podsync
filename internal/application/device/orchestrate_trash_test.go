package device

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
)

func TestEpisodesPreservesTrashPathsAndRunsPreparationBeforeApplyingFiles(t *testing.T) {
	root := t.TempDir()
	oldPath := "Podcasts/news/retained.mp3"
	oldAudio := filepath.Join(root, filepath.FromSlash(oldPath))
	if err := os.MkdirAll(filepath.Dir(oldAudio), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldAudio, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	playlistPath := "Playlists/Trash.m3u8"
	playlists := []PlaylistFile{
		{Relative: playlistPath, Content: []byte("#EXTM3U\n")},
		{Relative: "Podsync/managed-files.txt", Content: []byte(oldPath + "\n" + playlistPath + "\n")},
	}
	prepared := false
	options := EpisodeSyncOptions{
		MediaOps:      realMediaOperations(),
		Files:         realDeviceFiles(),
		PreservePaths: []string{oldPath},
		BeforeFilePlan: func() error {
			pending, err := (devicefs.Layout{Root: root}).LoadPendingManagedPaths()
			if err != nil {
				return err
			}
			if !containsPath(pending, oldPath) {
				t.Errorf("pending ownership %v does not include retained Trash file %q", pending, oldPath)
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(playlistPath))); !os.IsNotExist(err) {
				t.Errorf("playlist was applied before preparation hook: %v", err)
			}
			prepared = true
			return nil
		},
	}
	if err := Episodes(context.Background(), nil, t.TempDir(), root, nil, playlists, []string{oldPath}, media.Resolver{}, options); err != nil {
		t.Fatalf("Episodes() returned error: %v", err)
	}
	if !prepared {
		t.Fatal("BeforeFilePlan was not called")
	}
	if data, err := os.ReadFile(oldAudio); err != nil || string(data) != "audio" {
		t.Fatalf("retained Trash audio changed: %q, error %v", data, err)
	}
	manifest, err := os.ReadFile(filepath.Join(root, "Podsync", "managed-files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(manifest), oldPath+"\n") {
		t.Fatalf("committed manifest does not retain Trash audio: %q", manifest)
	}
}
