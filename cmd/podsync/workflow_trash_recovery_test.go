package main

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestSyncTrashMetadataCannotAdoptUnmanagedMedia(t *testing.T) {
	for _, stateSource := range []string{"committed", "pending"} {
		for _, trashEnabled := range []bool{false, true} {
			name := stateSource + "-trash-disabled"
			if trashEnabled {
				name = stateSource + "-trash-enabled"
			}
			t.Run(name, func(t *testing.T) {
				restoreRuntime := setCommandRuntime(logging.New(io.Discard), io.Discard, true, nil, false)
				defer restoreRuntime()

				root, layout, config, episodes, resolver := prepareTrashSyncFixture(t)
				config.Briefings = nil
				config.Feeds[0].Limit = 1
				config.Feeds[0].Order = curation.NewestFirst
				if trashEnabled {
					config.Trash = &curation.TrashConfig{Title: "Old Trash", Limit: 10}
				} else {
					config.Trash = nil
				}
				writeDeviceConfigFixture(t, layout.ConfigPath(), config)

				unmanagedPath := resolver.RelativePathFor(episodes[0])
				ownedTrashPath := resolver.RelativePathFor(episodes[1])
				unmanagedPendingDelete := "Podcasts/retired/Interrupted delete - 2026-12-05 -- 0123456789ab.mp3"
				managed, err := layout.LoadCommittedManagedPaths()
				if err != nil {
					t.Fatal(err)
				}
				managed = removePath(managed, unmanagedPath)
				managed = removePath(managed, unmanagedPendingDelete)
				if err := os.WriteFile(layout.ManifestPath(), manifestContent(managed), 0o644); err != nil {
					t.Fatal(err)
				}
				unmanagedFullPath := filepath.Join(root, filepath.FromSlash(unmanagedPath))
				if err := os.WriteFile(unmanagedFullPath, []byte("unmanaged Trash media"), 0o644); err != nil {
					t.Fatal(err)
				}
				pendingDeleteFullPath := filepath.Join(root, filepath.FromSlash(unmanagedPendingDelete))
				if err := os.MkdirAll(filepath.Dir(pendingDeleteFullPath), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(pendingDeleteFullPath, []byte("unmanaged pending deletion"), 0o644); err != nil {
					t.Fatal(err)
				}
				ownedFullPath := filepath.Join(root, filepath.FromSlash(ownedTrashPath))
				if err := os.WriteFile(ownedFullPath, []byte("owned Trash media"), 0o644); err != nil {
					t.Fatal(err)
				}

				trashPlaylist := "Playlists/Old Trash.m3u8"
				playlistContent := []byte("#EXTM3U\n#EXTINF:90,Episode 2\n../" + ownedTrashPath + "\n")
				if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(trashPlaylist)), playlistContent, 0o644); err != nil {
					t.Fatal(err)
				}
				state := devicefs.TrashState{
					Playlist: trashPlaylist,
					Entries: []devicefs.TrashEntry{
						{Relative: unmanagedPath, Title: episodes[0].Title, EnteredAt: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)},
						{Relative: ownedTrashPath, Identity: episodes[1].IdentityKey(), Title: episodes[1].Title, EnteredAt: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)},
					},
					PendingDeletes: []string{unmanagedPendingDelete},
				}
				if stateSource == "pending" {
					if err := layout.SavePendingTrashState(state); err != nil {
						t.Fatal(err)
					}
					if err := layout.SavePendingManagedPaths([]string{unmanagedPath, unmanagedPendingDelete}); err != nil {
						t.Fatal(err)
					}
				} else if err := layout.SaveTrashState(state); err != nil {
					t.Fatal(err)
				}

				for attempt := 1; attempt <= 2; attempt++ {
					if err := run([]string{"sync", "--device-root", root}); err != nil {
						t.Fatalf("sync reconciliation %d failed: %v", attempt, err)
					}
					committed, err := layout.LoadCommittedManagedPaths()
					if err != nil {
						t.Fatal(err)
					}
					if containsTrashPath(committed, unmanagedPath) || containsTrashPath(committed, unmanagedPendingDelete) {
						t.Fatalf("reconciliation %d adopted unmanaged Trash paths: %v", attempt, committed)
					}
					if !containsTrashPath(committed, ownedTrashPath) {
						t.Fatalf("reconciliation %d dropped legitimately owned Trash media %q: %v", attempt, ownedTrashPath, committed)
					}
					assertFileContent(t, unmanagedFullPath, "unmanaged Trash media")
					assertFileContent(t, pendingDeleteFullPath, "unmanaged pending deletion")
					assertFileContent(t, ownedFullPath, "owned Trash media")
				}

				if trashEnabled {
					committedTrash, _, err := layout.LoadCommittedTrashState()
					if err != nil {
						t.Fatal(err)
					}
					for _, entry := range committedTrash.Entries {
						if entry.Relative == unmanagedPath || entry.Relative == unmanagedPendingDelete {
							t.Fatalf("enabled Trash retained unmanaged entry %q", entry.Relative)
						}
					}
					if containsTrashPath(committedTrash.PendingDeletes, unmanagedPendingDelete) {
						t.Fatalf("enabled Trash retained unmanaged pending deletion %q", unmanagedPendingDelete)
					}
					updatedPlaylist, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trashPlaylist)))
					if err != nil {
						t.Fatal(err)
					}
					if !strings.Contains(string(updatedPlaylist), "../"+ownedTrashPath) || strings.Contains(string(updatedPlaylist), "../"+unmanagedPath) {
						t.Fatalf("enabled Trash playlist has incorrect membership: %s", updatedPlaylist)
					}
				} else {
					preservedPlaylist, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trashPlaylist)))
					if err != nil || string(preservedPlaylist) != string(playlistContent) {
						t.Fatalf("disabled Trash changed its committed playlist: %q, error %v", preservedPlaylist, err)
					}
				}

				config.Feeds[0].Filter.TitleContains = episodes[0].Title
				config.Feeds[0].Limit = 1
				writeDeviceConfigFixture(t, layout.ConfigPath(), config)
				err = run([]string{"sync", "--device-root", root})
				if err == nil || !strings.Contains(err.Error(), "unmanaged") || !strings.Contains(err.Error(), unmanagedPath) {
					t.Fatalf("sync selecting unmanaged destination error = %v, want refusal at %q", err, unmanagedPath)
				}
				assertFileContent(t, unmanagedFullPath, "unmanaged Trash media")
				committed, err := layout.LoadCommittedManagedPaths()
				if err != nil {
					t.Fatal(err)
				}
				if containsTrashPath(committed, unmanagedPath) {
					t.Fatalf("selected unmanaged destination was committed: %v", committed)
				}
			})
		}
	}
}

func containsTrashPath(paths []string, wanted string) bool {
	for _, relative := range paths {
		if relative == wanted {
			return true
		}
	}
	return false
}

func removePath(paths []string, value string) []string {
	result := paths[:0]
	for _, path := range paths {
		if path != value {
			result = append(result, path)
		}
	}
	return result
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil || string(content) != want {
		t.Fatalf("file %q = %q, error %v; want %q", path, content, err, want)
	}
}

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
	writeDeviceConfigFixture(t, configPath, renamedConfig)
	installDeviceConfigForTest(t, root, configPath)
	newPlaylistPath := "Playlists/Pending Trash Rename.m3u8"
	newPlaylistFullPath := filepath.Join(root, filepath.FromSlash(newPlaylistPath))
	if err := os.Mkdir(newPlaylistFullPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sync", "-device-root", root}); err == nil {
		t.Fatal("sync succeeded despite blocked renamed Trash playlist")
	}
	if _, err := os.Stat(layout.PendingTrashStatePath()); err != nil {
		t.Fatalf("interrupted rename did not retain pending Trash state: %v", err)
	}
	if _, err := os.Stat(layout.PendingSyncConfigPath()); !os.IsNotExist(err) {
		t.Fatalf("sync unexpectedly wrote pending config: %v", err)
	}
	disabledConfig := renamedConfig
	disabledConfig.Trash = nil
	writeDeviceConfigFixture(t, layout.ConfigPath(), disabledConfig)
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
	writeDeviceConfigFixture(t, configPath, renamedConfig)
	installDeviceConfigForTest(t, root, configPath)
	newPlaylistPath := "Playlists/Installed Trash Rename.m3u8"
	newPlaylistFullPath := filepath.Join(root, filepath.FromSlash(newPlaylistPath))
	if err := run([]string{"sync", "-device-root", root}); err == nil {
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

	disabledConfig := renamedConfig
	disabledConfig.Trash = nil
	writeDeviceConfigFixture(t, layout.ConfigPath(), disabledConfig)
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
