package devicefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildAndApplyFilePlan(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(source, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}

	plan, err := BuildFilePlan(
		[]string{"Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3"},
		[]FileCopy{{Source: source, Relative: "Podcasts/podcast-1/bbbbbbbbbbbbbbbb.mp3"}},
		[]PlaylistFile{{Relative: "Playlists/morning.m3u8", Content: []byte("playlist\n")}},
		nil,
	)
	if err != nil {
		t.Fatalf("BuildFilePlan() returned error: %v", err)
	}
	if len(plan.Deletes) != 1 || plan.Deletes[0] != "Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3" {
		t.Fatalf("got deletes %+v", plan.Deletes)
	}
	if err := os.MkdirAll(filepath.Join(root, "Music"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Music/user.mp3"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Podcasts/podcast-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ApplyFilePlan(context.Background(), root, plan); err != nil {
		t.Fatalf("ApplyFilePlan() returned error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3")); !os.IsNotExist(err) {
		t.Fatalf("old managed file still exists, error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Music/user.mp3")); err != nil {
		t.Fatalf("unmanaged file was removed: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "Podcasts/podcast-1/bbbbbbbbbbbbbbbb.mp3"))
	if err != nil || string(data) != "audio" {
		t.Fatalf("got copied data %q, error %v", data, err)
	}
}

func TestBuildFilePlanAcceptsReadablePlaylistPath(t *testing.T) {
	for _, relative := range []string{
		"Playlists/Süddeutsche Zeitung.m3u8",
		"Playlists/# DAILY BRIEFING.m3u8",
		"Playlists/× TRASH.m3u8",
		"Playlists/Ask a Spaceman!.m3u8",
		"Playlists/The World, the Universe + Us.m3u8",
		"Playlists/e\u0301.m3u8",
	} {
		if _, err := BuildFilePlan(nil, nil, []PlaylistFile{{Relative: relative}}, nil); err != nil {
			t.Errorf("BuildFilePlan() rejected readable playlist path %q: %v", relative, err)
		}
	}
}

func TestBuildFilePlanRejectsUnsafePlaylistPaths(t *testing.T) {
	for _, relative := range []string{
		"Playlists/.hidden.m3u8",
		"Playlists/../outside.m3u8",
		"Playlists/nested/name.m3u8",
		"Playlists/a:b.m3u8",
		"Playlists/a\\b.m3u8",
		"Playlists/name\x01.m3u8",
	} {
		if _, err := BuildFilePlan(nil, nil, []PlaylistFile{{Relative: relative}}, nil); err == nil {
			t.Errorf("BuildFilePlan() accepted unsafe playlist path %q", relative)
		}
	}
}

func TestApplyFilePlanReconcilesPrefixedPlaylistNamesWithoutDeletingUnmanagedFiles(t *testing.T) {
	root := t.TempDir()
	oldBriefing := "Playlists/DAILY BRIEFING.m3u8"
	oldTrash := "Playlists/TRASH.m3u8"
	briefing := "Playlists/# DAILY BRIEFING.m3u8"
	trash := "Playlists/× TRASH.m3u8"
	userPlaylist := "Playlists/User Playlist.m3u8"
	for relative, content := range map[string]string{
		oldBriefing:  "stale briefing",
		oldTrash:     "stale Trash",
		userPlaylist: "user playlist",
	} {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	manifest := "Podsync/managed-files.txt"
	managed := []string{oldBriefing, oldTrash}
	plan, err := BuildFilePlan(managed, nil, []PlaylistFile{
		{Relative: briefing, Content: []byte("current briefing")},
		{Relative: trash, Content: []byte("current Trash")},
		{Relative: manifest, Content: []byte(briefing + "\n" + trash + "\n")},
	}, nil)
	if err != nil {
		t.Fatalf("BuildFilePlan() returned error: %v", err)
	}
	if err := ApplyFilePlan(context.Background(), root, plan); err != nil {
		t.Fatalf("ApplyFilePlan() returned error: %v", err)
	}

	for relative, want := range map[string]string{
		briefing:     "current briefing",
		trash:        "current Trash",
		manifest:     briefing + "\n" + trash + "\n",
		userPlaylist: "user playlist",
	} {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative)))
		if err != nil || string(got) != want {
			t.Errorf("file %q = %q, error %v; want %q", relative, got, err, want)
		}
	}
	for _, relative := range []string{oldBriefing, oldTrash} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative))); !os.IsNotExist(err) {
			t.Errorf("obsolete managed playlist %q remains, error: %v", relative, err)
		}
	}
}

func TestBuildFilePlanRejectsEscapingPath(t *testing.T) {
	if _, err := BuildFilePlan(nil, []FileCopy{{Source: "audio", Relative: "../outside"}}, nil, nil); err == nil {
		t.Fatal("BuildFilePlan() accepted an escaping path")
	}
}

func TestApplyFilePlanReportsCopyAndPlaylistProgress(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(source, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := FilePlan{
		Copies:    []FileCopy{{Source: source, Relative: "Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3"}},
		Playlists: []PlaylistFile{{Relative: "Playlists/Daily Briefing.m3u8", Content: []byte("#EXTM3U\n")}},
	}
	var progress []FileProgress
	if err := ApplyFilePlanWithProgress(context.Background(), root, plan, func(current FileProgress) {
		progress = append(progress, current)
	}); err != nil {
		t.Fatal(err)
	}
	if len(progress) != 7 {
		t.Fatalf("got progress %+v", progress)
	}
	if progress[0].Phase != "copy" || progress[0].Completed != 0 || progress[0].Total != 1 {
		t.Fatalf("got copy phase progress %+v", progress[0])
	}
	if !progress[1].Started || progress[1].Relative != plan.Copies[0].Relative || progress[1].TotalBytes != 5 {
		t.Fatalf("got current-copy start progress %+v", progress[1])
	}
	if progress[2].Bytes != 5 || progress[2].TotalBytes != 5 || progress[2].Completed != 0 {
		t.Fatalf("got copy-byte progress %+v", progress[2])
	}
	if progress[3].Phase != "copy" || progress[3].Completed != 1 || progress[3].Total != 1 {
		t.Fatalf("got copy-completion progress %+v", progress[3])
	}
	if progress[4].Phase != "playlist" || progress[4].Completed != 0 || progress[4].Total != 1 {
		t.Fatalf("got playlist phase progress %+v", progress[4])
	}
	if !progress[5].Started || progress[5].Relative != plan.Playlists[0].Relative {
		t.Fatalf("got playlist start progress %+v", progress[5])
	}
	if progress[6].Phase != "playlist" || progress[6].Completed != 1 || progress[6].Total != 1 {
		t.Fatalf("got playlist completion progress %+v", progress[6])
	}
}

func TestApplyFilePlanLeavesIdenticalFilesUntouchedAndReplacesChangedPlaylist(t *testing.T) {
	root := t.TempDir()
	playlistPath := "Playlists/current.m3u8"
	changedPlaylistPath := "Playlists/changed.m3u8"
	manifestPath := "Podsync/managed-files.txt"
	playlistContent := []byte("#EXTM3U\n#EXTINF:180,Episode\n../Podcasts/feed/episode.mp3\n")
	changedPlaylistContent := []byte("#EXTM3U\nnew playlist\n")
	manifestContent := []byte("Podcasts/feed/episode.mp3\n" + playlistPath + "\n" + changedPlaylistPath + "\n")
	for relative, content := range map[string][]byte{
		playlistPath:        playlistContent,
		changedPlaylistPath: []byte("#EXTM3U\nold playlist\n"),
		manifestPath:        manifestContent,
	} {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	playlistBefore, err := os.Stat(filepath.Join(root, filepath.FromSlash(playlistPath)))
	if err != nil {
		t.Fatal(err)
	}
	manifestBefore, err := os.Stat(filepath.Join(root, filepath.FromSlash(manifestPath)))
	if err != nil {
		t.Fatal(err)
	}
	changedPlaylistFullPath := filepath.Join(root, filepath.FromSlash(changedPlaylistPath))
	changedPlaylistBefore, err := os.Stat(changedPlaylistFullPath)
	if err != nil {
		t.Fatal(err)
	}

	plan := FilePlan{Playlists: []PlaylistFile{
		{Relative: playlistPath, Content: playlistContent},
		{Relative: changedPlaylistPath, Content: changedPlaylistContent},
		{Relative: manifestPath, Content: manifestContent},
	}}
	var progress []FileProgress
	if err := ApplyFilePlanWithProgress(context.Background(), root, plan, func(current FileProgress) {
		progress = append(progress, current)
	}); err != nil {
		t.Fatal(err)
	}
	playlistAfter, err := os.Stat(filepath.Join(root, filepath.FromSlash(playlistPath)))
	if err != nil {
		t.Fatal(err)
	}
	manifestAfter, err := os.Stat(filepath.Join(root, filepath.FromSlash(manifestPath)))
	if err != nil {
		t.Fatal(err)
	}
	changedPlaylistAfter, err := os.Stat(changedPlaylistFullPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(playlistBefore, playlistAfter) || !os.SameFile(manifestBefore, manifestAfter) {
		t.Fatal("identical playlist or manifest was replaced")
	}
	if os.SameFile(changedPlaylistBefore, changedPlaylistAfter) {
		t.Fatal("changed playlist was not replaced")
	}
	if data, err := os.ReadFile(changedPlaylistFullPath); err != nil || string(data) != string(changedPlaylistContent) {
		t.Fatalf("changed playlist content = %q, error %v", data, err)
	}
	if len(progress) != 4 || progress[0].Phase != "playlist" || progress[0].Completed != 0 || progress[0].Total != 1 || !progress[1].Started || progress[1].Relative != changedPlaylistPath || progress[2].Phase != "playlist" || progress[2].Completed != 1 || progress[2].Total != 1 || progress[2].Relative != changedPlaylistPath || progress[3].Phase != "manifest" || !progress[3].Unchanged {
		t.Fatalf("playlist progress = %+v, want one changed playlist", progress)
	}
}

func TestBuildFilePlanRejectsUnownedManifestPaths(t *testing.T) {
	for _, current := range []string{"iPod_Control/iTunes/iTunesDB", "Podsync/podsync.db", "Music/manual.mp3", "Podcasts/feed-1/aaaaaaaaaaaaaaaa.mp3", "Podcasts/feed-10/aaaaaaaaaaaaaaaa.mp3"} {
		if _, err := BuildFilePlan([]string{current}, nil, nil, nil); err == nil {
			t.Fatalf("BuildFilePlan() accepted %q", current)
		}
	}
}

func TestBuildFilePlanRejectsLegacyMediaDirectoryPathsForCopies(t *testing.T) {
	for _, directory := range []string{"feed-1", "feed-10"} {
		path := "Podcasts/" + directory + "/aaaaaaaaaaaaaaaa.mp3"
		if _, err := BuildFilePlan(nil, []FileCopy{{Relative: path}}, nil, nil); err == nil {
			t.Errorf("BuildFilePlan() accepted desired path in legacy media directory %q", path)
		}
	}
}

func TestBuildFilePlanAcceptsNearMatchMediaDirectories(t *testing.T) {
	for _, directory := range []string{"feed-0", "feed-01", "feed-", "feed-x", "Feed-1"} {
		t.Run(directory, func(t *testing.T) {
			path := "Podcasts/" + directory + "/episode.mp3"
			if _, err := BuildFilePlan(nil, []FileCopy{{Relative: path}}, nil, nil); err != nil {
				t.Fatalf("BuildFilePlan() rejected near-match media path %q: %v", path, err)
			}
		})
	}
}

func TestVerifyManagedFiles(t *testing.T) {
	root := t.TempDir()
	path := "Podcasts/podcast/episode.mp3"
	destination := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyManagedFiles(root, []string{path}); err != nil {
		t.Fatal(err)
	}
	if err := VerifyManagedFiles(root, []string{"Podcasts/podcast/missing.mp3"}); err == nil {
		t.Fatal("VerifyManagedFiles() accepted a missing file")
	}
}

func TestVerifyManagedFilesReportsEachValidatedPath(t *testing.T) {
	root := t.TempDir()
	managed := []string{"Podcasts/news/one.mp3", "Podcasts/news/two.mp3"}
	for _, relative := range managed {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("audio"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var progress []FileProgress
	if err := VerifyManagedFilesWithProgress(root, managed, func(event FileProgress) {
		progress = append(progress, event)
	}); err != nil {
		t.Fatal(err)
	}
	if len(progress) != 3 || progress[0].Phase != "verify" || progress[0].Total != 2 || progress[0].Completed != 0 {
		t.Fatalf("verification start progress = %+v", progress)
	}
	for index, relative := range managed {
		event := progress[index+1]
		if event.Phase != "verify" || event.Completed != index+1 || event.Total != 2 || event.Relative != relative {
			t.Errorf("verification progress %d = %+v, want %d/2 for %q", index+1, event, index+1, relative)
		}
	}
}

func TestApplyFilePlanRejectsSymlinkedParent(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, "Podcasts")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := ApplyFilePlan(context.Background(), root, FilePlan{Playlists: []PlaylistFile{{Relative: "Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3"}}}); err == nil {
		t.Fatal("ApplyFilePlan() followed a symlink")
	}
}

func TestBuildFilePlanRejectsDuplicateDestination(t *testing.T) {
	if _, err := BuildFilePlan(nil, []FileCopy{{Source: "one", Relative: "Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3"}}, []PlaylistFile{{Relative: "Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3"}}, nil); err == nil {
		t.Fatal("BuildFilePlan() accepted duplicate destinations")
	}
}

func TestApplyFilePlanCancellationLeavesExistingDestinationUntouched(t *testing.T) {
	root := t.TempDir()
	destination := filepath.Join(root, "Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3")
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(source, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ApplyFilePlan(ctx, root, FilePlan{Copies: []FileCopy{{Source: source, Relative: "Podcasts/podcast-1/aaaaaaaaaaaaaaaa.mp3"}}}); err == nil {
		t.Fatal("ApplyFilePlan() accepted a canceled context")
	}
	data, err := os.ReadFile(destination)
	if err != nil || string(data) != "old" {
		t.Fatalf("existing destination changed to %q, error %v", data, err)
	}
}

func TestApplyFilePlanHonorsCancellationWhenPlaylistsAreUnchanged(t *testing.T) {
	root := t.TempDir()
	playlistPath := "Playlists/current.m3u8"
	manifestPath := "Podsync/managed-files.txt"
	playlistContent := []byte("#EXTM3U\n")
	manifestContent := []byte(playlistPath + "\n")
	for relative, content := range map[string][]byte{
		playlistPath: playlistContent,
		manifestPath: manifestContent,
	} {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	plan := FilePlan{Playlists: []PlaylistFile{
		{Relative: playlistPath, Content: playlistContent},
		{Relative: manifestPath, Content: manifestContent},
	}}
	if err := ApplyFilePlan(ctx, root, plan); !errors.Is(err, context.Canceled) {
		t.Fatalf("ApplyFilePlan() error = %v, want context cancellation", err)
	}
}

func TestApplyFilePlanVerifiesDeviceBeforeEachMutation(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(source, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(root, "Podcasts/podcast-1/stale.mp3")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	checks := 0
	plan := FilePlan{
		Copies: []FileCopy{{Source: source, Relative: "Podcasts/podcast-1/current.mp3"}},
		Playlists: []PlaylistFile{
			{Relative: "Playlists/current.m3u8", Content: []byte("playlist\n")},
			{Relative: "Podsync/managed-files.txt", Content: []byte("Podcasts/podcast-1/current.mp3\n")},
		},
		Deletes: []string{"Podcasts/podcast-1/stale.mp3"},
		VerifyDevice: func() error {
			checks++
			if checks == 3 {
				return errors.New("device replaced")
			}
			return nil
		},
	}

	if err := ApplyFilePlan(context.Background(), root, plan); err == nil {
		t.Fatal("ApplyFilePlan() accepted a device verification failure")
	}
	if checks != 3 {
		t.Fatalf("device verification ran %d times, want 3", checks)
	}
	if _, err := os.Stat(filepath.Join(root, "Podcasts/podcast-1/current.mp3")); err != nil {
		t.Fatalf("copy was not installed before verification failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Playlists/current.m3u8")); err != nil {
		t.Fatalf("playlist was not installed before verification failure: %v", err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("stale file was removed after verification failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Podsync/managed-files.txt")); !os.IsNotExist(err) {
		t.Fatalf("manifest was installed after verification failure, error: %v", err)
	}
}
