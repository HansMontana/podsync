package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	syncpkg "sync"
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
	assertFallbackInitialConditions(t, fixture)
	runPartialFallbackSync(t, fixture)
	assertFallbackWasInitiallyPendingDeletion(t, fixture)

	assertRecoveredPartialFallback(t, fixture)
}

func TestSyncPartialFallbackDoesNotFinalizeWhenPendingTrashSaveFails(t *testing.T) {
	fixture := preparePartialFallbackSyncFixture(t, true, false)
	defer fixture.server.Close()
	assertFallbackInitialConditions(t, fixture)

	// Episode 3 may be copied and checkpointed by the completed first chunk.
	// The assertions below distinguish that valid checkpoint from final-plan
	// playlist, deletion, and manifest application.
	err := runPartialFallbackCommand(t, fixture)
	if err == nil ||
		!strings.Contains(err.Error(), "reconcile partial episode plan") ||
		!strings.Contains(err.Error(), "update pending Trash state after preserving fallback media") {
		t.Errorf("sync error = %v, want the revised pending-Trash save failure after fallback reconciliation", err)
	}
	assertFallbackWasInitiallyPendingDeletion(t, fixture)
	if !fixture.observer.blocked() {
		t.Errorf("pending-Trash write failure was not injected after the initial pending state was saved")
	}
	if err := fixture.observer.restorePendingState(); err != nil {
		t.Fatalf("restore pending Trash state after injected failure: %v", err)
	}

	pending, exists, err := fixture.layout.LoadPendingTrashState()
	if err != nil || !exists {
		t.Errorf("pending Trash after failed fallback reconciliation = %+v, exists %t, error %v", pending, exists, err)
	}
	if !containsTrashPath(pending.PendingDeletes, fixture.fallbackPath) {
		t.Errorf("failed revised save changed the initial pending deletions: %v", pending.PendingDeletes)
	}
	if !containsTrashPath(pending.PendingDeletes, fixture.staleDeletePath) {
		t.Errorf("failed revised save lost unrelated pending deletion %q: %v", fixture.staleDeletePath, pending.PendingDeletes)
	}

	playlist, err := os.ReadFile(filepath.Join(fixture.root, filepath.FromSlash(fixture.dailyPlaylist)))
	if err != nil {
		t.Errorf("read briefing after pending-Trash save failure: %v", err)
	} else if string(playlist) != string(fixture.previousPlaylist) {
		t.Errorf("briefing changed despite pending Trash persistence failure: %q", playlist)
	}
	if _, err := os.Lstat(filepath.Join(fixture.root, filepath.FromSlash("Playlists/Trash.m3u8"))); !os.IsNotExist(err) {
		t.Errorf("final Trash playlist was applied despite pending-Trash save failure; stat error = %v", err)
	}
	assertFileContent(t, filepath.Join(fixture.root, filepath.FromSlash(fixture.fallbackPath)), "audio")
	assertFileContent(t, filepath.Join(fixture.root, filepath.FromSlash(fixture.staleDeletePath)), "previously pending deletion")

	managed, err := fixture.layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Errorf("load ownership after pending-Trash save failure: %v", err)
	}
	if !containsTrashPath(managed, fixture.acquiredPath) {
		t.Errorf("completed chunk did not retain its checkpointed media ownership %q: %v", fixture.acquiredPath, managed)
	}
	if !containsTrashPath(managed, fixture.fallbackPath) || !containsTrashPath(managed, fixture.staleDeletePath) {
		t.Errorf("final manifest application ran after pending-Trash save failure: %v", managed)
	}
	if containsTrashPath(managed, "Playlists/Trash.m3u8") {
		t.Errorf("final Trash playlist ownership was committed despite pending-Trash save failure: %v", managed)
	}
	signatures, err := fixture.layout.LoadMediaSignatures()
	if err != nil {
		t.Errorf("load media signatures after pending-Trash save failure: %v", err)
	}
	if signatures[fixture.fallbackPath] != fixture.fallbackSignature {
		t.Errorf("fallback signature after pending-Trash save failure = %q, want %q", signatures[fixture.fallbackPath], fixture.fallbackSignature)
	}
	if signatures[fixture.acquiredPath] == "" {
		t.Errorf("completed chunk did not checkpoint its acquired media signature: %v", signatures)
	}
}

func TestSyncPartialFallbackKeepsPendingTrashSafeWhenFinalizationIsInterrupted(t *testing.T) {
	fixture := preparePartialFallbackSyncFixture(t, false, true)
	defer fixture.server.Close()
	assertFallbackInitialConditions(t, fixture)

	err := runPartialFallbackCommand(t, fixture)
	if err == nil || !strings.Contains(err.Error(), `install "Playlists/Trash.m3u8"`) {
		t.Fatalf("sync error = %v, want failure installing the final Trash playlist", err)
	}
	assertFallbackWasInitiallyPendingDeletion(t, fixture)

	pending, exists, err := fixture.layout.LoadPendingTrashState()
	if err != nil || !exists {
		t.Fatalf("pending Trash after interrupted finalization = %+v, exists %t, error %v", pending, exists, err)
	}
	if pending.Playlist != "Playlists/Trash.m3u8" {
		t.Fatalf("pending Trash playlist = %q, want Playlists/Trash.m3u8", pending.Playlist)
	}
	if hasTrashEntry(pending.Entries, fixture.fallbackPath) {
		t.Errorf("interrupted finalization retained fallback in planned Trash entries: %+v", pending.Entries)
	}
	if containsTrashPath(pending.PendingDeletes, fixture.fallbackPath) {
		t.Errorf("interrupted finalization left fallback scheduled for deletion: %v", pending.PendingDeletes)
	}
	if !containsTrashPath(pending.PendingDeletes, fixture.staleDeletePath) {
		t.Errorf("interrupted finalization lost unrelated pending deletion %q: %v", fixture.staleDeletePath, pending.PendingDeletes)
	}
	assertFileContent(t, filepath.Join(fixture.root, filepath.FromSlash(fixture.fallbackPath)), "audio")
	assertFileContent(t, filepath.Join(fixture.root, filepath.FromSlash(fixture.staleDeletePath)), "previously pending deletion")
	signatures, err := fixture.layout.LoadMediaSignatures()
	if err != nil {
		t.Fatal(err)
	}
	if signatures[fixture.fallbackPath] != fixture.fallbackSignature {
		t.Fatalf("fallback signature after interrupted finalization = %q, want preserved %q", signatures[fixture.fallbackPath], fixture.fallbackSignature)
	}
	if err := os.RemoveAll(filepath.Join(fixture.root, filepath.FromSlash("Playlists/Trash.m3u8"))); err != nil {
		t.Fatalf("remove deterministic Trash playlist blocker: %v", err)
	}
	runPartialFallbackSync(t, fixture)
	assertRecoveredPartialFallback(t, fixture)
}

type partialFallbackFixture struct {
	root              string
	layout            devicefs.Layout
	server            *httptest.Server
	dailyPlaylist     string
	previousPlaylist  []byte
	fallbackPath      string
	fallbackSignature string
	acquiredPath      string
	unavailablePath   string
	staleDeletePath   string
	observer          *pendingTrashPlanObserver
}

func preparePartialFallbackSyncFixture(t *testing.T, failPendingWrite, interruptFinalization bool) partialFallbackFixture {
	t.Helper()
	root, layout, config, episodes, resolver := prepareTrashSyncFixture(t)
	config.Feeds = []curation.LogicalFeed{{
		ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst, Limit: 2,
	}}
	config.Briefings = []curation.Briefing{{
		ID: "daily", Title: "Daily", Sections: []curation.BriefingSection{{
			Feed: "news", Order: curation.NewestFirst, Limit: 1,
		}},
	}}
	config.Trash = &curation.TrashConfig{Title: "Trash", Limit: 1}
	writeDeviceConfigFixture(t, layout.ConfigPath(), config)

	fixture := partialFallbackFixture{
		root:              root,
		layout:            layout,
		dailyPlaylist:     "Playlists/Daily.m3u8",
		fallbackPath:      resolver.RelativePathFor(episodes[0]),
		fallbackSignature: "prior-fallback-delivery-signature",
		acquiredPath:      resolver.RelativePathFor(episodes[2]),
		unavailablePath:   resolver.RelativePathFor(episodes[3]),
		staleDeletePath:   "Podcasts/retired/previously-pending-delete.mp3",
	}
	fixture.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/unavailable.mp3") {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("audio"))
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
		if state.Episodes[index].IdentityKey() == episodes[2].IdentityKey() {
			state.Episodes[index].Enclosure.URL = fixture.server.URL + "/available.mp3"
		}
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

	for _, relative := range []string{fixture.acquiredPath, fixture.unavailablePath} {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(relative))); err != nil {
			t.Fatal(err)
		}
	}
	fixture.previousPlaylist = []byte("#EXTM3U\n#EXTINF:60,Episode 1\n../" + fixture.fallbackPath + "\n")
	playlistFile := filepath.Join(root, filepath.FromSlash(fixture.dailyPlaylist))
	if err := os.WriteFile(playlistFile, fixture.previousPlaylist, 0o644); err != nil {
		t.Fatal(err)
	}
	managed, err := layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	managed = appendUnique(managed, fixture.dailyPlaylist)
	managed = appendUnique(managed, fixture.staleDeletePath)
	if err := os.WriteFile(layout.ManifestPath(), []byte(manifestContent(managed)), 0o644); err != nil {
		t.Fatal(err)
	}
	staleDeleteFile := filepath.Join(root, filepath.FromSlash(fixture.staleDeletePath))
	if err := os.MkdirAll(filepath.Dir(staleDeleteFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staleDeleteFile, []byte("previously pending deletion"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := layout.SaveMediaSignatures(map[string]string{fixture.fallbackPath: fixture.fallbackSignature}); err != nil {
		t.Fatal(err)
	}
	if err := layout.SaveTrashState(devicefs.TrashState{
		Playlist:       "Playlists/Old Trash.m3u8",
		PendingDeletes: []string{fixture.staleDeletePath},
	}); err != nil {
		t.Fatal(err)
	}
	fixture.observer = &pendingTrashPlanObserver{
		layout:               layout,
		failAfterInitialSave: failPendingWrite,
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
	restoreRuntime := setCommandRuntime(logging.New(fixture.observer), io.Discard, true, nil, false)
	defer restoreRuntime()
	return runWithSettings([]string{"sync", "--device-root", fixture.root}, fixture.server.Client(), partialFallbackSettings())
}

type pendingTrashPlanObserver struct {
	mu                   syncpkg.Mutex
	layout               devicefs.Layout
	failAfterInitialSave bool
	initialState         devicefs.TrashState
	initialObserved      bool
	injected             bool
	observationErr       error
}

// Copy progress occurs after BeforeFilePlan has saved the initial pending Trash
// state. Replacing that file at this point makes only the later fallback update
// fail, without a timing race or a production test hook.
func (observer *pendingTrashPlanObserver) Write(p []byte) (int, error) {
	if !strings.Contains(string(p), "Copied files") {
		return len(p), nil
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	if observer.initialObserved || observer.observationErr != nil {
		return len(p), nil
	}
	state, exists, err := observer.layout.LoadPendingTrashState()
	if err != nil {
		observer.observationErr = fmt.Errorf("load initial pending Trash state: %w", err)
		return len(p), nil
	}
	if !exists {
		observer.observationErr = fmt.Errorf("initial pending Trash state was not saved before copied-file progress")
		return len(p), nil
	}
	observer.initialState = state
	observer.initialObserved = true
	if !observer.failAfterInitialSave {
		return len(p), nil
	}
	pendingPath := observer.layout.PendingTrashStatePath()
	backupPath := pendingPath + ".test-backup"
	if err := os.Rename(pendingPath, backupPath); err != nil {
		observer.observationErr = fmt.Errorf("save initial pending Trash state for test restoration: %w", err)
		return len(p), nil
	}
	if err := os.Mkdir(pendingPath, 0o755); err != nil {
		_ = os.Rename(backupPath, pendingPath)
		observer.observationErr = fmt.Errorf("install deterministic pending Trash write blocker: %w", err)
		return len(p), nil
	}
	observer.injected = true
	return len(p), nil
}

func (observer *pendingTrashPlanObserver) snapshot() (devicefs.TrashState, bool, bool, error) {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	return observer.initialState, observer.initialObserved, observer.injected, observer.observationErr
}

func (observer *pendingTrashPlanObserver) blocked() bool {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	return observer.injected
}

func (observer *pendingTrashPlanObserver) restorePendingState() error {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	if !observer.injected {
		return fmt.Errorf("pending Trash write blocker was not installed")
	}
	pendingPath := observer.layout.PendingTrashStatePath()
	backupPath := pendingPath + ".test-backup"
	if err := os.RemoveAll(pendingPath); err != nil {
		return fmt.Errorf("remove pending Trash write blocker: %w", err)
	}
	if err := os.Rename(backupPath, pendingPath); err != nil {
		return fmt.Errorf("restore initial pending Trash state: %w", err)
	}
	observer.injected = false
	return nil
}

func assertFallbackInitialConditions(t *testing.T, fixture partialFallbackFixture) {
	t.Helper()
	managed, err := fixture.layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if !containsTrashPath(managed, fixture.fallbackPath) {
		t.Fatalf("initial committed manifest omits fallback %q: %v", fixture.fallbackPath, managed)
	}
	playlist, err := os.ReadFile(filepath.Join(fixture.root, filepath.FromSlash(fixture.dailyPlaylist)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(playlist), "../"+fixture.fallbackPath) {
		t.Fatalf("initial briefing does not reference fallback %q: %q", fixture.fallbackPath, playlist)
	}
	assertFileContent(t, filepath.Join(fixture.root, filepath.FromSlash(fixture.fallbackPath)), "audio")
	signatures, err := fixture.layout.LoadMediaSignatures()
	if err != nil {
		t.Fatal(err)
	}
	if signatures[fixture.fallbackPath] != fixture.fallbackSignature {
		t.Fatalf("initial fallback signature = %q, want %q", signatures[fixture.fallbackPath], fixture.fallbackSignature)
	}
	initial, _, err := fixture.layout.LoadCommittedTrashState()
	if err != nil {
		t.Fatal(err)
	}
	if hasTrashEntry(initial.Entries, fixture.fallbackPath) || containsTrashPath(initial.PendingDeletes, fixture.fallbackPath) {
		t.Fatalf("fallback was already represented in committed Trash state: %+v", initial)
	}
}

func assertFallbackWasInitiallyPendingDeletion(t *testing.T, fixture partialFallbackFixture) {
	t.Helper()
	state, observed, injected, err := fixture.observer.snapshot()
	if err != nil {
		t.Fatalf("observe initial pending Trash save: %v", err)
	}
	if !observed {
		t.Fatal("did not observe copied media after the initial pending-Trash save")
	}
	if fixture.observer.failAfterInitialSave && !injected {
		t.Fatal("did not install the revised-save failure after observing the initial pending-Trash save")
	}
	if !containsTrashPath(state.PendingDeletes, fixture.fallbackPath) {
		t.Fatalf("fallback was not initially scheduled for Trash deletion: %+v", state)
	}
	if hasTrashEntry(state.Entries, fixture.fallbackPath) {
		t.Fatalf("fallback was already retained in initial planned Trash entries: %+v", state.Entries)
	}
	if !containsTrashPath(state.PendingDeletes, fixture.staleDeletePath) {
		t.Fatalf("unrelated pending deletion missing from initial Trash plan: %+v", state)
	}
}

func hasTrashEntry(entries []devicefs.TrashEntry, relative string) bool {
	for _, entry := range entries {
		if entry.Relative == relative {
			return true
		}
	}
	return false
}

func assertRecoveredPartialFallback(t *testing.T, fixture partialFallbackFixture) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(fixture.root, filepath.FromSlash(fixture.fallbackPath))); err != nil {
		t.Errorf("fallback media was not retained: %v", err)
	}
	playlist, err := os.ReadFile(filepath.Join(fixture.root, filepath.FromSlash(fixture.dailyPlaylist)))
	if err != nil {
		t.Errorf("read recovered briefing: %v", err)
	} else if !strings.Contains(string(playlist), "../"+fixture.fallbackPath) ||
		strings.Contains(string(playlist), "../"+fixture.unavailablePath) {
		t.Errorf("recovered briefing playlist = %q; want only the playable fallback instead of the unavailable episode", playlist)
	}

	trashState, err := fixture.layout.LoadTrashState()
	if err != nil {
		t.Errorf("load committed Trash state: %v", err)
	}
	if hasTrashEntry(trashState.Entries, fixture.fallbackPath) {
		t.Errorf("fallback episode was entered into Trash: %+v", trashState)
	}
	if containsTrashPath(trashState.PendingDeletes, fixture.fallbackPath) {
		t.Errorf("fallback episode remains scheduled for Trash deletion: %v", trashState.PendingDeletes)
	}
	trashPlaylist, err := os.ReadFile(filepath.Join(fixture.root, filepath.FromSlash(trashState.Playlist)))
	if err != nil {
		t.Errorf("read committed Trash playlist %q: %v", trashState.Playlist, err)
	} else if strings.Contains(string(trashPlaylist), fixture.fallbackPath) {
		t.Errorf("fallback episode appears in Trash playlist: %q", trashPlaylist)
	}

	managed, err := fixture.layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Errorf("load committed manifest: %v", err)
	}
	if !containsTrashPath(managed, fixture.fallbackPath) {
		t.Errorf("committed manifest omits fallback media %q: %v", fixture.fallbackPath, managed)
	}
	if containsTrashPath(managed, fixture.staleDeletePath) {
		t.Errorf("committed manifest retains deleted pending path %q: %v", fixture.staleDeletePath, managed)
	}
	signatures, err := fixture.layout.LoadMediaSignatures()
	if err != nil {
		t.Errorf("load committed media signatures: %v", err)
	}
	if signatures[fixture.fallbackPath] != fixture.fallbackSignature {
		t.Errorf("fallback signature = %q, want preserved %q", signatures[fixture.fallbackPath], fixture.fallbackSignature)
	}
	if signatures[fixture.acquiredPath] == "" {
		t.Errorf("acquired media delivery signature is missing: %v", signatures)
	}
	if _, err := os.Stat(filepath.Join(fixture.root, filepath.FromSlash(fixture.staleDeletePath))); !os.IsNotExist(err) {
		t.Errorf("stale pending-deletion media remains after successful retry: stat error = %v", err)
	}
	if _, exists, err := fixture.layout.LoadPendingTrashState(); err != nil || exists {
		t.Errorf("pending Trash remains after successful retry: exists=%t, error=%v", exists, err)
	}
}

func partialFallbackSettings() hostconfig.Config {
	settings := hostconfig.Default()
	settings.Cache.MaxSizeMiB = 0
	return settings
}
