package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestSyncTrashDryRunAndInterruptedRenameRecovery(t *testing.T) {
	root, layout, oldConfig, episodes, resolver := prepareTrashSyncFixture(t)
	newConfig := oldConfig
	newConfig.Trash = &curation.TrashConfig{Title: "New Trash", Limit: 1}
	configPath := filepath.Join(t.TempDir(), "updated.toml")
	writeDeviceConfigFixture(t, configPath, newConfig)
	installDeviceConfigForTest(t, root, configPath)

	manifestBefore, err := os.ReadFile(layout.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	configBefore, err := os.ReadFile(layout.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	oldTrashPath := "Playlists/Old Trash.m3u8"
	newTrashPath := "Playlists/New Trash.m3u8"
	oldTrashBefore, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(oldTrashPath)))
	if err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sync", "--device-root", root, "--no-action"}); err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	manifestAfter, err := os.ReadFile(layout.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	configAfter, err := os.ReadFile(layout.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	oldTrashAfter, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(oldTrashPath)))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(manifestBefore, manifestAfter) || !reflect.DeepEqual(configBefore, configAfter) || !reflect.DeepEqual(oldTrashBefore, oldTrashAfter) {
		t.Fatal("dry-run changed device files")
	}
	if _, err := os.Stat(layout.PendingTrashStatePath()); !os.IsNotExist(err) {
		t.Fatalf("dry-run wrote pending Trash state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(newTrashPath))); !os.IsNotExist(err) {
		t.Fatalf("dry-run wrote the renamed playlist: %v", err)
	}

	newTrashFullPath := filepath.Join(root, filepath.FromSlash(newTrashPath))
	if err := os.Mkdir(newTrashFullPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sync", "-device-root", root}); err == nil {
		t.Fatal("sync succeeded despite a blocked Trash playlist destination")
	}
	if _, err := os.Stat(layout.PendingSyncConfigPath()); !os.IsNotExist(err) {
		t.Fatalf("sync unexpectedly wrote pending configuration: %v", err)
	}
	pendingTrash, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	if pendingTrash.Playlist != newTrashPath || len(pendingTrash.Entries) != 1 || len(pendingTrash.PendingDeletes) != 1 {
		t.Fatalf("pending Trash state does not describe the interrupted plan: %+v", pendingTrash)
	}
	wantTrashEpisode := episodes[2]
	if pendingTrash.Entries[0].Identity != wantTrashEpisode.IdentityKey() {
		t.Fatalf("pending Trash entry = %+v, want episode %q", pendingTrash.Entries[0], wantTrashEpisode.IdentityKey())
	}
	if pendingTrash.PendingDeletes[0] != resolver.RelativePathFor(episodes[1]) {
		t.Fatalf("pending deletions = %v, want second episode path", pendingTrash.PendingDeletes)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(oldTrashPath))); err != nil {
		t.Fatalf("old playlist was removed before new playlist was installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(episodes[1])))); err != nil {
		t.Fatalf("episode queued for deletion was removed before playlist writes completed: %v", err)
	}

	if err := os.Remove(newTrashFullPath); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("sync did not recover interrupted Trash rename: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(oldTrashPath))); !os.IsNotExist(err) {
		t.Fatalf("old Trash playlist remains after rename recovery: %v", err)
	}
	trashPlaylist, err := os.ReadFile(newTrashFullPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(trashPlaylist), "Episode 3") || strings.Contains(string(trashPlaylist), "Episode 1") || strings.Contains(string(trashPlaylist), "Episode 2") || strings.Contains(string(trashPlaylist), "Episode 4") {
		t.Fatalf("Trash playlist does not contain only the selected retired episode: %s", trashPlaylist)
	}
	for index, episode := range episodes {
		fullPath := filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(episode)))
		if index == 1 {
			if _, err := os.Stat(fullPath); !os.IsNotExist(err) {
				t.Fatalf("episode outside the Trash limit still exists: %v", err)
			}
			continue
		}
		if _, err := os.Stat(fullPath); err != nil {
			t.Fatalf("active or retained episode %d is missing: %v", index+1, err)
		}
	}
	newsPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "News.m3u8"))
	if err != nil || !strings.Contains(string(newsPlaylist), "Episode 4") || strings.Contains(string(newsPlaylist), "Episode 1") {
		t.Fatalf("normal feed playlist is incorrect: %s, error %v", newsPlaylist, err)
	}
	briefingPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "Morning.m3u8"))
	if err != nil || !strings.Contains(string(briefingPlaylist), "Episode 1") || strings.Contains(string(briefingPlaylist), "Episode 4") {
		t.Fatalf("briefing playlist is incorrect: %s, error %v", briefingPlaylist, err)
	}
	unplayedPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "Unplayed.m3u8"))
	if err != nil || !strings.Contains(string(unplayedPlaylist), "Episode 4") || strings.Contains(string(unplayedPlaylist), "Episode 1") || strings.Contains(string(unplayedPlaylist), "Episode 3") {
		t.Fatalf("consumed-episode briefing is incorrect: %s, error %v", unplayedPlaylist, err)
	}

	state, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Playlist != newTrashPath || len(state.Entries) != 1 || len(state.PendingDeletes) != 0 {
		t.Fatalf("committed Trash state = %+v", state)
	}
	enteredAt := state.Entries[0].EnteredAt
	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("repeat sync failed: %v", err)
	}
	state, err = layout.LoadTrashState()
	if err != nil || len(state.Entries) != 1 || !state.Entries[0].EnteredAt.Equal(enteredAt) {
		t.Fatalf("repeat sync changed Trash admission state: %+v, error %v", state, err)
	}

	playlistBeforeDisable, err := os.ReadFile(newTrashFullPath)
	if err != nil {
		t.Fatal(err)
	}
	configWithoutTrash := newConfig
	configWithoutTrash.Trash = nil
	writeDeviceConfigFixture(t, layout.ConfigPath(), configWithoutTrash)
	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("sync after disabling Trash failed: %v", err)
	}
	playlistAfterDisable, err := os.ReadFile(newTrashFullPath)
	if err != nil || !reflect.DeepEqual(playlistAfterDisable, playlistBeforeDisable) {
		t.Fatalf("disabled Trash playlist changed: %q, error %v", playlistAfterDisable, err)
	}
	stateAfterDisable, err := layout.LoadTrashState()
	if err != nil || !reflect.DeepEqual(stateAfterDisable, state) {
		t.Fatalf("disabled Trash changed its retained state: %+v, error %v", stateAfterDisable, err)
	}

	conflictingConfig := configWithoutTrash
	conflictingConfig.Feeds[0].Title = "New Trash"
	writeDeviceConfigFixture(t, layout.ConfigPath(), conflictingConfig)
	if err := run([]string{"sync", "-device-root", root}); err == nil || !strings.Contains(err.Error(), "conflicts with the preserved Trash playlist") {
		t.Fatalf("sync accepted a playlist collision with disabled Trash: %v", err)
	}
	playlistAfterCollision, err := os.ReadFile(newTrashFullPath)
	if err != nil || !reflect.DeepEqual(playlistAfterCollision, playlistBeforeDisable) {
		t.Fatalf("collision attempt changed the preserved Trash playlist: %q, error %v", playlistAfterCollision, err)
	}
}

func TestSyncKeepsPartiallyListenedEpisodeActiveUntilNoSelectionIncludesIt(t *testing.T) {
	root, layout, config, episodes, resolver := prepareTrashSyncFixture(t)
	config.Feeds[0].Limit = len(episodes)
	config.Feeds[0].UnplayedOnly = true
	config.Briefings[0].Sections[0].Limit = len(episodes)
	config.Briefings[0].Sections[0].UnplayedOnly = true
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)

	partial := episodes[len(episodes)-1]
	logPath := filepath.Join(root, ".rockbox", "playback1.log")
	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := fmt.Fprintf(logFile, "300:20:100:/%s\n", resolver.RelativePathFor(partial))
	closeErr := logFile.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}

	if err := run([]string{"sync", "--device-root", root}); err != nil {
		t.Fatalf("sync with partial playback failed: %v", err)
	}
	feedPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "News.m3u8"))
	if err != nil || !strings.Contains(string(feedPlaylist), filepath.Base(resolver.RelativePathFor(partial))) {
		t.Fatalf("regular feed did not retain partially listened episode: %s, error %v", feedPlaylist, err)
	}
	briefingPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "Morning.m3u8"))
	if err != nil || strings.Contains(string(briefingPlaylist), filepath.Base(resolver.RelativePathFor(partial))) {
		t.Fatalf("briefing retained consumed partial episode: %s, error %v", briefingPlaylist, err)
	}
	trash, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	trashContainsPartial := func() bool {
		for _, entry := range trash.Entries {
			if entry.Relative == resolver.RelativePathFor(partial) {
				return true
			}
		}
		return false
	}
	if trashContainsPartial() {
		t.Fatalf("active partial episode was admitted to Trash: %+v", trash.Entries)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RelativePathFor(partial)))); err != nil {
		t.Fatalf("active partial episode media is missing: %v", err)
	}

	config.Feeds[0].Filter.TitleContains = "Episode 1"
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)
	if err := run([]string{"sync", "--device-root", root}); err != nil {
		t.Fatalf("sync after partial episode leaves all active selections failed: %v", err)
	}
	trash, err = layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	if !trashContainsPartial() {
		t.Fatalf("unselected partial episode was not eligible for Trash: %+v", trash.Entries)
	}
}

func TestSyncPreservesConfiguredBriefingAndTrashPlaylistNames(t *testing.T) {
	root, layout, config, _, _ := prepareTrashSyncFixture(t)
	config.Briefings[0].Title = "# Morning"
	config.Trash.Title = "× Old Trash"
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)

	staleManaged := []string{"Playlists/Morning.m3u8", "Playlists/TRASH.m3u8"}
	managed, err := layout.LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	managed = append(managed, staleManaged...)
	for _, relative := range append(append([]string(nil), staleManaged...), "Playlists/User Playlist.m3u8") {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("old content"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(layout.ManifestPath(), []byte(manifestContent(managed)), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := run([]string{"sync", "--device-root", root}); err != nil {
		t.Fatalf("sync failed: %v", err)
	}

	newPaths := []string{"Playlists/# Morning.m3u8", "Playlists/× Old Trash.m3u8"}
	for _, relative := range newPaths {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative))); err != nil {
			t.Errorf("configured playlist %q was not written: %v", relative, err)
		}
	}
	for _, relative := range append(append([]string(nil), staleManaged...), "Playlists/Old Trash.m3u8") {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative))); !os.IsNotExist(err) {
			t.Errorf("stale managed playlist %q remains, error: %v", relative, err)
		}
	}
	userPlaylist := filepath.Join(root, "Playlists", "User Playlist.m3u8")
	if got, err := os.ReadFile(userPlaylist); err != nil || string(got) != "old content" {
		t.Errorf("unmanaged user playlist = %q, error %v", got, err)
	}

	gotManaged, err := layout.LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	managedSet := pathSet(gotManaged)
	for _, relative := range newPaths {
		if _, exists := managedSet[relative]; !exists {
			t.Errorf("managed paths do not include %q: %v", relative, gotManaged)
		}
	}
	for _, relative := range staleManaged {
		if _, exists := managedSet[relative]; exists {
			t.Errorf("managed paths still include stale path %q", relative)
		}
	}
	trashState, err := layout.LoadTrashState()
	if err != nil || trashState.Playlist != newPaths[1] {
		t.Errorf("Trash state playlist = %q, error %v; want %q", trashState.Playlist, err, newPaths[1])
	}
}

func prepareTrashSyncFixture(t *testing.T) (string, devicefs.Layout, curation.Config, []catalog.Episode, media.Resolver) {
	t.Helper()
	root := t.TempDir()
	layout := devicefs.Layout{Root: root}
	config := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}},
		Feeds:   []curation.LogicalFeed{{ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst, Limit: 1}},
		Briefings: []curation.Briefing{{
			ID:       "morning",
			Title:    "Morning",
			Sections: []curation.BriefingSection{{Feed: "news", Order: curation.OldestFirst, Limit: 1}},
		}, {
			ID:    "unplayed",
			Title: "Unplayed",
			Sections: []curation.BriefingSection{
				{Feed: "news", Order: curation.OldestFirst, Limit: 1, UnplayedOnly: true},
				{Feed: "news", Order: curation.NewestFirst, Limit: 2, UnplayedOnly: true},
			},
		}},
		Trash: &curation.TrashConfig{Title: "Old Trash", Limit: 1},
	}
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)
	episodes := []catalog.Episode{
		trashWorkflowEpisode("one", "Episode 1", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
		trashWorkflowEpisode("two", "Episode 2", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)),
		trashWorkflowEpisode("three", "Episode 3", time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)),
		trashWorkflowEpisode("four", "Episode 4", time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)),
	}
	repository, err := sqlitecatalog.NewSQLiteRepository(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	state := catalog.Catalog{
		Feeds:    []catalog.Feed{{ID: 1, Name: "news", URL: "https://example.com/news.xml"}},
		Episodes: episodes,
	}
	if err := repository.Save(state); err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}
	resolver := media.Resolver{1: "news"}
	managed := make([]string, 0, len(episodes)+1)
	for _, episode := range episodes {
		relative := resolver.RelativePathFor(episode)
		managed = append(managed, relative)
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("audio"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTrashPath := "Playlists/Old Trash.m3u8"
	managed = append(managed, oldTrashPath)
	if err := os.MkdirAll(filepath.Join(root, "Playlists"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(oldTrashPath)), []byte("#EXTM3U\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rockboxDirectory := filepath.Join(root, ".rockbox")
	if err := os.MkdirAll(rockboxDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	var playbackLog strings.Builder
	fmt.Fprintf(&playbackLog, "100:20:100:/%s\n", resolver.RelativePathFor(episodes[0]))
	fmt.Fprintf(&playbackLog, "200:20:100:/%s\n", resolver.RelativePathFor(episodes[2]))
	if err := os.WriteFile(filepath.Join(rockboxDirectory, "playback1.log"), []byte(playbackLog.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layout.ManifestPath(), manifestContent(managed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := layout.SaveTrashState(devicefs.TrashState{Playlist: oldTrashPath}); err != nil {
		t.Fatal(err)
	}
	return root, layout, config, episodes, resolver
}

func trashWorkflowEpisode(guid, title string, published time.Time) catalog.Episode {
	return catalog.Episode{
		FeedID:      1,
		GUID:        guid,
		Title:       title,
		PublishedAt: published,
		Enclosure: catalog.Enclosure{
			URL:    "https://example.com/" + guid + ".mp3",
			Type:   "audio/mpeg",
			Length: 5,
		},
	}
}
