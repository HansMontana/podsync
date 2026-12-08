package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestDisablingTrashDuringInterruptedRenamePreservesCommittedPlaylist(t *testing.T) {
	root, layout, currentConfig, _, _ := prepareTrashSyncFixture(t)
	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("initial Trash sync failed: %v", err)
	}
	committedState, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	if len(committedState.Entries) != 1 {
		t.Fatalf("initial Trash state has %d entries, want one", len(committedState.Entries))
	}
	oldPlaylistPath := committedState.Playlist
	oldPlaylistFullPath := filepath.Join(root, filepath.FromSlash(oldPlaylistPath))
	oldPlaylist, err := os.ReadFile(oldPlaylistFullPath)
	if err != nil {
		t.Fatal(err)
	}

	renamedConfig := currentConfig
	renamedConfig.Trash = &curation.TrashConfig{Title: "Pending Trash Rename", Limit: 1}
	configPath := filepath.Join(t.TempDir(), "renamed.toml")
	if err := tomlconfig.Save(configPath, renamedConfig); err != nil {
		t.Fatal(err)
	}
	newPlaylistPath := "Playlists/Pending Trash Rename.m3u8"
	newPlaylistFullPath := filepath.Join(root, filepath.FromSlash(newPlaylistPath))
	if err := os.Mkdir(newPlaylistFullPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sync", "-device-root", root, "-config", configPath}); err == nil {
		t.Fatal("sync succeeded despite blocked renamed Trash playlist")
	}
	if _, err := os.Stat(layout.PendingTrashStatePath()); err != nil {
		t.Fatalf("interrupted rename did not retain pending Trash state: %v", err)
	}
	if _, err := os.Stat(layout.PendingSyncConfigPath()); err != nil {
		t.Fatalf("interrupted rename did not retain pending config: %v", err)
	}

	if err := layout.ClearPendingSyncConfig(); err != nil {
		t.Fatal(err)
	}
	disabledConfig := renamedConfig
	disabledConfig.Trash = nil
	if err := tomlconfig.Save(layout.ConfigPath(), disabledConfig); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(newPlaylistFullPath); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("sync after disabling Trash failed: %v", err)
	}

	gotPlaylist, err := os.ReadFile(oldPlaylistFullPath)
	if err != nil || !reflect.DeepEqual(gotPlaylist, oldPlaylist) {
		t.Fatalf("committed Trash playlist was not preserved: %q, error %v", gotPlaylist, err)
	}
	if _, err := os.Stat(newPlaylistFullPath); !os.IsNotExist(err) {
		t.Fatalf("uncommitted renamed playlist remains after disabling Trash: %v", err)
	}
	gotState, err := layout.LoadTrashState()
	if err != nil || !reflect.DeepEqual(gotState, committedState) {
		t.Fatalf("committed Trash state changed: %+v, error %v", gotState, err)
	}
	if _, err := os.Stat(layout.PendingTrashStatePath()); !os.IsNotExist(err) {
		t.Fatalf("abandoned pending Trash state remains: %v", err)
	}
}

func TestDisablingTrashAfterNewPlaylistInstallPreservesPendingPlaylist(t *testing.T) {
	root, layout, currentConfig, _, _ := prepareTrashSyncFixture(t)
	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("initial Trash sync failed: %v", err)
	}
	committedState, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	oldPlaylistFullPath := filepath.Join(root, filepath.FromSlash(committedState.Playlist))
	if err := os.Remove(oldPlaylistFullPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(oldPlaylistFullPath, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(oldPlaylistFullPath, "preserve-until-retry")
	if err := os.WriteFile(sentinel, []byte("test"), 0o644); err != nil {
		t.Fatal(err)
	}

	renamedConfig := currentConfig
	renamedConfig.Trash = &curation.TrashConfig{Title: "Installed Trash Rename", Limit: 1}
	configPath := filepath.Join(t.TempDir(), "renamed.toml")
	if err := tomlconfig.Save(configPath, renamedConfig); err != nil {
		t.Fatal(err)
	}
	newPlaylistPath := "Playlists/Installed Trash Rename.m3u8"
	newPlaylistFullPath := filepath.Join(root, filepath.FromSlash(newPlaylistPath))
	if err := run([]string{"sync", "-device-root", root, "-config", configPath}); err == nil {
		t.Fatal("sync succeeded despite blocked deletion of the prior playlist")
	}
	newPlaylist, err := os.ReadFile(newPlaylistFullPath)
	if err != nil {
		t.Fatalf("new playlist was not installed before deletion failed: %v", err)
	}
	pendingState, err := layout.LoadTrashState()
	if err != nil || pendingState.Playlist != newPlaylistPath {
		t.Fatalf("pending Trash state = %+v, error %v", pendingState, err)
	}

	if err := layout.ClearPendingSyncConfig(); err != nil {
		t.Fatal(err)
	}
	disabledConfig := renamedConfig
	disabledConfig.Trash = nil
	if err := tomlconfig.Save(layout.ConfigPath(), disabledConfig); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sentinel); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(oldPlaylistFullPath); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("sync after disabling Trash failed: %v", err)
	}
	gotPlaylist, err := os.ReadFile(newPlaylistFullPath)
	if err != nil || !reflect.DeepEqual(gotPlaylist, newPlaylist) {
		t.Fatalf("installed pending Trash playlist changed: %q, error %v", gotPlaylist, err)
	}
	gotState, err := layout.LoadTrashState()
	if err != nil || gotState.Playlist != newPlaylistPath || len(gotState.PendingDeletes) != 0 {
		t.Fatalf("preserved pending Trash state = %+v, error %v", gotState, err)
	}
	if _, err := os.Stat(layout.PendingTrashStatePath()); !os.IsNotExist(err) {
		t.Fatalf("pending Trash state remains after preservation: %v", err)
	}
}
