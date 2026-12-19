package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestSyncPartialFallbackRetainsMediaAndExcludesItFromTrash(t *testing.T) {
	fixture := preparePartialFallbackSyncFixture(t, false, false)
	defer fixture.server.Close()
	runPartialFallbackSync(t, fixture)

	playlist, err := os.ReadFile(filepath.Join(fixture.root, filepath.FromSlash(fixture.dailyPlaylist)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(playlist), "../"+fixture.fallbackPath) || strings.Contains(string(playlist), "../"+fixture.unavailablePath) {
		t.Fatalf("recovered briefing playlist = %q; want only the playable fallback instead of the unavailable episode", playlist)
	}
	trashState, err := fixture.layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range trashState.Entries {
		if entry.Relative == fixture.fallbackPath {
			t.Fatalf("fallback episode was entered into Trash: %+v", entry)
		}
	}
	trashPlaylist, err := os.ReadFile(filepath.Join(fixture.root, filepath.FromSlash(trashState.Playlist)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(trashPlaylist), fixture.fallbackPath) {
		t.Fatalf("fallback episode appears in Trash playlist: %q", trashPlaylist)
	}
	managed, err := fixture.layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if !containsTrashPath(managed, fixture.fallbackPath) {
		t.Fatalf("managed manifest omits fallback media %q: %v", fixture.fallbackPath, managed)
	}
	signatures, err := fixture.layout.LoadMediaSignatures()
	if err != nil {
		t.Fatal(err)
	}
	if signatures[fixture.fallbackPath] != fixture.fallbackSignature {
		t.Fatalf("fallback signature = %q, want preserved %q", signatures[fixture.fallbackPath], fixture.fallbackSignature)
	}
	assertFileContent(t, filepath.Join(fixture.root, filepath.FromSlash(fixture.fallbackPath)), "audio")
}

func TestSyncPartialFallbackDoesNotFinalizeWhenPendingTrashSaveFails(t *testing.T) {
	fixture := preparePartialFallbackSyncFixture(t, true, false)
	defer fixture.server.Close()

	err := runPartialFallbackCommand(t, fixture)
	if err == nil || !strings.Contains(err.Error(), "save pending Trash state") {
		t.Fatalf("sync error = %v, want pending Trash persistence failure", err)
	}
	if err := os.RemoveAll(fixture.layout.PendingTrashStatePath()); err != nil {
		t.Fatal(err)
	}
	playlist, err := os.ReadFile(filepath.Join(fixture.root, filepath.FromSlash(fixture.dailyPlaylist)))
	if err != nil || string(playlist) != string(fixture.previousPlaylist) {
		t.Fatalf("briefing changed despite pending Trash persistence failure: %q, error %v", playlist, err)
	}
	managed, err := fixture.layout.LoadCommittedManagedPaths()
	if err != nil || !containsTrashPath(managed, fixture.fallbackPath) {
		t.Fatalf("committed fallback ownership = %v, error %v", managed, err)
	}
	signatures, err := fixture.layout.LoadMediaSignatures()
	if err != nil || signatures[fixture.fallbackPath] != fixture.fallbackSignature {
		t.Fatalf("fallback signature after pending-state failure = %v, error %v", signatures, err)
	}
	assertFileContent(t, filepath.Join(fixture.root, filepath.FromSlash(fixture.fallbackPath)), "audio")
}

func TestSyncPartialFallbackKeepsPendingTrashSafeWhenFinalizationIsInterrupted(t *testing.T) {
	fixture := preparePartialFallbackSyncFixture(t, false, true)
	defer fixture.server.Close()

	err := runPartialFallbackCommand(t, fixture)
	if err == nil {
		t.Fatal("sync succeeded despite blocked final Trash playlist")
	}
	pending, exists, err := fixture.layout.LoadPendingTrashState()
	if err != nil || !exists {
		t.Fatalf("pending Trash after interrupted finalization = %+v, exists %t, error %v", pending, exists, err)
	}
	if pending.Playlist != "Playlists/Trash.m3u8" {
		t.Fatalf("pending Trash playlist = %q, want Playlists/Trash.m3u8", pending.Playlist)
	}
	for _, entry := range pending.Entries {
		if entry.Relative == fixture.fallbackPath {
			t.Fatalf("interrupted finalization marked fallback for Trash deletion: %+v", entry)
		}
	}
	if containsTrashPath(pending.PendingDeletes, fixture.fallbackPath) {
		t.Fatalf("interrupted finalization scheduled fallback for deletion: %v", pending.PendingDeletes)
	}
	signatures, err := fixture.layout.LoadMediaSignatures()
	if err != nil || signatures[fixture.fallbackPath] != fixture.fallbackSignature {
		t.Fatalf("fallback signature after interrupted finalization = %v, error %v", signatures, err)
	}
	assertFileContent(t, filepath.Join(fixture.root, filepath.FromSlash(fixture.fallbackPath)), "audio")
}

type partialFallbackFixture struct {
	root              string
	layout            devicefs.Layout
	server            *httptest.Server
	dailyPlaylist     string
	previousPlaylist  []byte
	fallbackPath      string
	fallbackSignature string
	unavailablePath   string
}

func preparePartialFallbackSyncFixture(t *testing.T, failPendingWrite, interruptFinalization bool) partialFallbackFixture {
	t.Helper()
	root, layout, config, episodes, resolver := prepareTrashSyncFixture(t)
	config.Feeds = []curation.LogicalFeed{{
		ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst, Limit: 1,
	}}
	config.Briefings = []curation.Briefing{{
		ID: "daily", Title: "Daily", Sections: []curation.BriefingSection{{
			Feed: "news", Order: curation.NewestFirst, Limit: 1,
		}},
	}}
	config.Trash = &curation.TrashConfig{Title: "Trash", Limit: 10}
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)

	fixture := partialFallbackFixture{
		root:              root,
		layout:            layout,
		dailyPlaylist:     "Playlists/Daily.m3u8",
		fallbackPath:      resolver.RelativePathFor(episodes[2]),
		fallbackSignature: "prior-fallback-delivery-signature",
		unavailablePath:   resolver.RelativePathFor(episodes[3]),
	}
	fixture.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if failPendingWrite {
			if err := os.Mkdir(layout.PendingTrashStatePath(), 0o755); err != nil && !os.IsExist(err) {
				http.Error(w, "could not prepare pending Trash persistence failure: "+err.Error(), http.StatusInternalServerError)
				return
			}
		}
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))

	repository, err := sqlitecatalog.NewSQLiteRepository(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	state, err := repository.Load()
	if err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	for index := range state.Episodes {
		if state.Episodes[index].IdentityKey() == episodes[3].IdentityKey() {
			state.Episodes[index].Enclosure.URL = fixture.server.URL + "/unavailable.mp3"
		}
	}
	if err := repository.Save(state); err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(filepath.Join(root, filepath.FromSlash(fixture.unavailablePath))); err != nil {
		t.Fatal(err)
	}
	fixture.previousPlaylist = []byte("#EXTM3U\n#EXTINF:60,Episode 3\n../" + fixture.fallbackPath + "\n")
	playlistFile := filepath.Join(root, filepath.FromSlash(fixture.dailyPlaylist))
	if err := os.WriteFile(playlistFile, fixture.previousPlaylist, 0o644); err != nil {
		t.Fatal(err)
	}
	managed, err := layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	managed = appendUnique(managed, fixture.dailyPlaylist)
	if err := os.WriteFile(layout.ManifestPath(), []byte(manifestContent(managed)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := layout.SaveMediaSignatures(map[string]string{fixture.fallbackPath: fixture.fallbackSignature}); err != nil {
		t.Fatal(err)
	}
	if err := layout.SaveTrashState(devicefs.TrashState{}); err != nil {
		t.Fatal(err)
	}
	if interruptFinalization {
		blocked := filepath.Join(root, "Playlists", "Trash.m3u8")
		if err := os.Mkdir(blocked, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return fixture
}

func runPartialFallbackSync(t *testing.T, fixture partialFallbackFixture) {
	t.Helper()
	err := runPartialFallbackCommand(t, fixture)
	if err == nil || commandExitCode(err) != 2 {
		t.Fatalf("sync error = %v, want partial completion after successful recovery finalization", err)
	}
}

func runPartialFallbackCommand(t *testing.T, fixture partialFallbackFixture) error {
	t.Helper()
	restoreRuntime := setCommandRuntime(logging.New(io.Discard), io.Discard, true, nil, false)
	defer restoreRuntime()
	return runWithSettings([]string{"sync", "--device-root", fixture.root}, fixture.server.Client(), partialFallbackSettings())
}

func partialFallbackSettings() hostconfig.Config {
	settings := hostconfig.Default()
	settings.Cache.MaxSizeMiB = 0
	return settings
}
