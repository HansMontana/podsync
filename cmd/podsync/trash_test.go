package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestPlanTrashSelectsGlobalNewestRecentlyRetiredFiles(t *testing.T) {
	root := t.TempDir()
	resolver := media.Resolver{1: "world", 2: "arts"}
	first := trashTestEpisode(1, "first", "First", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	second := trashTestEpisode(1, "second", "Second", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	third := trashTestEpisode(2, "third", "Third", time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	managed := []string{resolver.RelativePathFor(first), resolver.RelativePathFor(second), resolver.RelativePathFor(third)}
	writeTrashTestFiles(t, root, managed)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	plan, err := planTrash(
		root,
		&curation.TrashConfig{Title: "Papierkorb", Limit: 1},
		catalog.Catalog{Episodes: []catalog.Episode{first, second, third}},
		map[string]catalog.Episode{first.IdentityKey(): first},
		devicefs.TrashState{},
		managed,
		resolver,
		devicefs.New(),
		now,
	)
	if err != nil {
		t.Fatalf("planTrash() returned error: %v", err)
	}
	if len(plan.state.Entries) != 1 || plan.state.Entries[0].Identity != third.IdentityKey() {
		t.Fatalf("got Trash entries %+v, want only newest eligible episode", plan.state.Entries)
	}
	if !plan.state.Entries[0].EnteredAt.Equal(now) {
		t.Fatalf("entry time = %v, want %v", plan.state.Entries[0].EnteredAt, now)
	}
	if plan.state.Playlist != "Playlists/Papierkorb.m3u8" || plan.playlist == nil {
		t.Fatalf("got playlist state %+v and file %+v", plan.state, plan.playlist)
	}
	if got := string(plan.playlist.Content); !strings.Contains(got, "Third") || strings.Contains(got, "First") || strings.Contains(got, "Second") {
		t.Fatalf("Trash playlist has unexpected contents: %s", got)
	}
	if !reflect.DeepEqual(plan.preserve, []string{managed[2]}) {
		t.Fatalf("preserved paths = %v, want %v", plan.preserve, []string{managed[2]})
	}
}

func TestPlanTrashPreservesAdmissionTimeAcrossRuns(t *testing.T) {
	root := t.TempDir()
	resolver := media.Resolver{1: "news"}
	first := trashTestEpisode(1, "first", "First", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	second := trashTestEpisode(1, "second", "Second", time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC))
	managed := []string{resolver.RelativePathFor(first), resolver.RelativePathFor(second)}
	writeTrashTestFiles(t, root, managed)
	config := &curation.TrashConfig{Limit: 10}
	current := catalog.Catalog{Episodes: []catalog.Episode{first, second}}
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	firstPlan, err := planTrash(root, config, current, map[string]catalog.Episode{}, devicefs.TrashState{}, managed, resolver, devicefs.New(), now)
	if err != nil {
		t.Fatal(err)
	}
	initialAdmission := firstPlan.state.Entries[0].EnteredAt
	secondPlan, err := planTrash(root, config, current, map[string]catalog.Episode{}, firstPlan.state, managed, resolver, devicefs.New(), now.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range secondPlan.state.Entries {
		if !entry.EnteredAt.Equal(initialAdmission) {
			t.Fatalf("entry %q admission time changed to %v, want %v", entry.Title, entry.EnteredAt, initialAdmission)
		}
	}
}

func TestPlanTrashDoesNotReAdmitEntriesPendingDeletionAfterInterruption(t *testing.T) {
	root := t.TempDir()
	resolver := media.Resolver{1: "news"}
	older := trashTestEpisode(1, "older", "Older", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	newer := trashTestEpisode(1, "newer", "Newer", time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC))
	managed := []string{resolver.RelativePathFor(older), resolver.RelativePathFor(newer)}
	writeTrashTestFiles(t, root, managed)
	config := &curation.TrashConfig{Limit: 1}
	current := catalog.Catalog{Episodes: []catalog.Episode{older, newer}}
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	first, err := planTrash(root, config, current, nil, devicefs.TrashState{}, managed, resolver, devicefs.New(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.state.Entries) != 1 || len(first.state.PendingDeletes) != 1 || first.state.PendingDeletes[0] != managed[0] {
		t.Fatalf("initial plan = %+v, want the older file pending deletion", first.state)
	}
	second, err := planTrash(root, config, current, nil, first.state, managed, resolver, devicefs.New(), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(second.state.Entries) != 1 || second.state.Entries[0].Identity != newer.IdentityKey() {
		t.Fatalf("retry re-admitted an episode pending deletion: %+v", second.state)
	}
	if !second.state.Entries[0].EnteredAt.Equal(first.state.Entries[0].EnteredAt) {
		t.Fatalf("retry changed retained admission time from %v to %v", first.state.Entries[0].EnteredAt, second.state.Entries[0].EnteredAt)
	}
	if len(second.state.PendingDeletes) != 1 || second.state.PendingDeletes[0] != managed[0] {
		t.Fatalf("retry lost pending deletion: %v", second.state.PendingDeletes)
	}
}

func TestPlanTrashUnownedMetadataDoesNotAffectAdmissionOrPendingDeletion(t *testing.T) {
	root := t.TempDir()
	resolver := media.Resolver{1: "news"}
	owned := trashTestEpisode(1, "owned", "Owned", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	ownedPendingDelete := trashTestEpisode(1, "owned-pending-delete", "Owned pending delete", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	unownedEntry := trashTestEpisode(1, "unowned-entry", "Unowned entry", time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	unownedPendingDelete := trashTestEpisode(1, "unowned-pending-delete", "Unowned pending delete", time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	ownedPath := resolver.RelativePathFor(owned)
	ownedPendingDeletePath := resolver.RelativePathFor(ownedPendingDelete)
	unownedEntryPath := resolver.RelativePathFor(unownedEntry)
	unownedPendingDeletePath := resolver.RelativePathFor(unownedPendingDelete)
	writeTrashTestFiles(t, root, []string{ownedPath, ownedPendingDeletePath, unownedEntryPath, unownedPendingDeletePath})

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	plan, err := planTrash(
		root,
		&curation.TrashConfig{Limit: 10},
		catalog.Catalog{Episodes: []catalog.Episode{owned, ownedPendingDelete, unownedEntry, unownedPendingDelete}},
		map[string]catalog.Episode{},
		devicefs.TrashState{
			Entries:        []devicefs.TrashEntry{{Relative: unownedEntryPath, Title: unownedEntry.Title, EnteredAt: now.Add(24 * time.Hour)}},
			PendingDeletes: []string{ownedPendingDeletePath, unownedPendingDeletePath},
		},
		[]string{ownedPath, ownedPendingDeletePath},
		resolver,
		devicefs.New(),
		now,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.state.Entries) != 1 || plan.state.Entries[0].Relative != ownedPath {
		t.Fatalf("Trash entries = %+v, want only owned path %q", plan.state.Entries, ownedPath)
	}
	if !plan.state.Entries[0].EnteredAt.Equal(now) {
		t.Fatalf("new owned entry admission = %v, want %v unaffected by unowned future metadata", plan.state.Entries[0].EnteredAt, now)
	}
	if len(plan.state.PendingDeletes) != 1 || plan.state.PendingDeletes[0] != ownedPendingDeletePath {
		t.Fatalf("pending deletions = %v, want only owned interrupted deletion %q", plan.state.PendingDeletes, ownedPendingDeletePath)
	}
	if !reflect.DeepEqual(plan.preserve, []string{ownedPath}) {
		t.Fatalf("preserved paths = %v, want only owned Trash media %q", plan.preserve, ownedPath)
	}
}

func TestPlanTrashAdmissionTimeRemainsMonotonicAcrossHostClocks(t *testing.T) {
	root := t.TempDir()
	resolver := media.Resolver{1: "news"}
	previousEpisode := trashTestEpisode(1, "previous", "Previous", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	newEpisode := trashTestEpisode(1, "new", "New", time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC))
	previousPath := resolver.RelativePathFor(previousEpisode)
	newPath := resolver.RelativePathFor(newEpisode)
	writeTrashTestFiles(t, root, []string{previousPath, newPath})
	previousAdmission := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	previous := devicefs.TrashState{Entries: []devicefs.TrashEntry{{
		Identity:  previousEpisode.IdentityKey(),
		Relative:  previousPath,
		Title:     previousEpisode.Title,
		EnteredAt: previousAdmission,
	}}}
	plan, err := planTrash(
		root,
		&curation.TrashConfig{Limit: 2},
		catalog.Catalog{Episodes: []catalog.Episode{previousEpisode, newEpisode}},
		nil,
		previous,
		[]string{previousPath, newPath},
		resolver,
		devicefs.New(),
		time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.state.Entries) != 2 || plan.state.Entries[0].Identity != newEpisode.IdentityKey() {
		t.Fatalf("new entry did not sort after the prior Trash admission: %+v", plan.state.Entries)
	}
	if want := previousAdmission.Add(time.Nanosecond); !plan.state.Entries[0].EnteredAt.Equal(want) {
		t.Fatalf("new admission time = %v, want monotonic time %v", plan.state.Entries[0].EnteredAt, want)
	}
}

func TestPlanTrashUsesFilenameForUnmatchedManagedFile(t *testing.T) {
	root := t.TempDir()
	relative := "Podcasts/removed/Orphan title - 2026-03-04 -- 0123456789ab.mp3"
	writeTrashTestFiles(t, root, []string{relative})
	plan, err := planTrash(
		root,
		&curation.TrashConfig{Limit: 5},
		catalog.Catalog{},
		map[string]catalog.Episode{},
		devicefs.TrashState{},
		[]string{relative},
		media.Resolver{},
		devicefs.New(),
		time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
	)
	if err != nil {
		t.Fatalf("planTrash() returned error: %v", err)
	}
	if len(plan.state.Entries) != 1 {
		t.Fatalf("got entries %+v", plan.state.Entries)
	}
	entry := plan.state.Entries[0]
	if entry.Identity != "" {
		t.Fatalf("unmatched file was assigned domain identity %q", entry.Identity)
	}
	if entry.Title != "Orphan title" || !entry.PublishedAt.Equal(time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("filename fallback metadata = %+v", entry)
	}
}

func TestPlanTrashDisabledPreservesExistingPlaylistAndEntries(t *testing.T) {
	root := t.TempDir()
	state := devicefs.TrashState{
		Playlist: "Playlists/Old trash title.m3u8",
		Entries:  []devicefs.TrashEntry{{Relative: "Podcasts/old/episode.mp3", Title: "Episode", EnteredAt: time.Unix(1, 0)}},
	}
	writeTrashTestFiles(t, root, []string{state.Playlist, state.Entries[0].Relative})
	plan, err := planTrash(root, nil, catalog.Catalog{}, nil, state, []string{state.Playlist, state.Entries[0].Relative}, media.Resolver{}, devicefs.New(), time.Now())
	if err != nil {
		t.Fatalf("planTrash() returned error: %v", err)
	}
	if plan.enabled || plan.playlist != nil || !reflect.DeepEqual(plan.state, state) {
		t.Fatalf("disabled plan changed state or generated a playlist: %+v", plan)
	}
	if len(plan.preserve) != 2 {
		t.Fatalf("disabled plan preserves %v, want audio and prior playlist", plan.preserve)
	}
}

func trashTestEpisode(feedID int64, guid, title string, published time.Time) catalog.Episode {
	return catalog.Episode{
		FeedID:      feedID,
		GUID:        guid,
		Title:       title,
		Duration:    90 * time.Second,
		PublishedAt: published,
		Enclosure:   catalog.Enclosure{URL: "https://example.com/" + guid + ".mp3", Type: "audio/mpeg"},
	}
}

func writeTrashTestFiles(t *testing.T, root string, relatives []string) {
	t.Helper()
	for _, relative := range relatives {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("audio"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
