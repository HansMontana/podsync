package devicefs

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestTrashStatePersistsAcrossLayoutReopen(t *testing.T) {
	root := t.TempDir()
	state := TrashState{
		Playlist: "Playlists/Papierkorb.m3u8",
		Entries: []TrashEntry{{
			Identity:        "guid:3:episode",
			Relative:        "Podcasts/news/episode -- 0123456789ab.mp3",
			Title:           "episode",
			DurationSeconds: 87,
			EnteredAt:       time.Date(2026, 12, 8, 12, 30, 0, 0, time.UTC),
		}},
		PendingDeletes: []string{"Podcasts/news/old episode -- fedcba987654.mp3"},
	}
	if err := (Layout{Root: root}).SaveTrashState(state); err != nil {
		t.Fatalf("SaveTrashState() returned error: %v", err)
	}
	stateInfo, err := os.Stat((Layout{Root: root}).TrashStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if err := (Layout{Root: root}).SaveTrashState(state); err != nil {
		t.Fatalf("repeat SaveTrashState() returned error: %v", err)
	}
	unchangedInfo, err := os.Stat((Layout{Root: root}).TrashStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(stateInfo, unchangedInfo) {
		t.Fatal("unchanged Trash state file was replaced")
	}
	got, err := (Layout{Root: root}).LoadTrashState()
	if err != nil {
		t.Fatalf("LoadTrashState() returned error: %v", err)
	}
	if !reflect.DeepEqual(got, state) {
		t.Fatalf("got Trash state %+v, want %+v", got, state)
	}
}

func TestPendingTrashStateTakesPrecedenceUntilCleared(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	committed := TrashState{Entries: []TrashEntry{{Relative: "Podcasts/news/old.mp3", Title: "old", EnteredAt: time.Unix(1, 0).UTC()}}}
	pending := TrashState{Entries: []TrashEntry{{Relative: "Podcasts/news/new.mp3", Title: "new", EnteredAt: time.Unix(2, 0).UTC()}}}
	if err := layout.SaveTrashState(committed); err != nil {
		t.Fatal(err)
	}
	if err := layout.SavePendingTrashState(pending); err != nil {
		t.Fatal(err)
	}
	got, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, pending) {
		t.Fatalf("got pending state %+v, want %+v", got, pending)
	}
	if err := layout.SaveTrashState(pending); err != nil {
		t.Fatal(err)
	}
	if err := layout.ClearPendingTrashState(); err != nil {
		t.Fatal(err)
	}
	got, err = layout.LoadTrashState()
	if err != nil || !reflect.DeepEqual(got, pending) {
		t.Fatalf("got committed state %+v, error %v", got, err)
	}
}

func TestTrashStateRejectsUnsafeEntriesAndSymlinks(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	invalid := TrashState{Entries: []TrashEntry{{Relative: "Podcasts/../outside.mp3", Title: "unsafe", EnteredAt: time.Now()}}}
	if err := layout.SaveTrashState(invalid); err == nil {
		t.Fatal("SaveTrashState() accepted a path traversal")
	}
	if err := os.MkdirAll(layout.StateDirectory(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(layout.StateDirectory(), "elsewhere"), layout.TrashStatePath()); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := layout.LoadTrashState(); err == nil {
		t.Fatal("LoadTrashState() accepted a symlink")
	}
}

func TestTrashStateRejectsSymlinkedStateDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	layout := Layout{Root: root}
	if err := os.Symlink(outside, layout.StateDirectory()); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := layout.SaveTrashState(TrashState{}); err == nil {
		t.Fatal("SaveTrashState() followed a symlinked state directory")
	}
	if _, err := layout.LoadTrashState(); err == nil {
		t.Fatal("LoadTrashState() followed a symlinked state directory")
	}
}
