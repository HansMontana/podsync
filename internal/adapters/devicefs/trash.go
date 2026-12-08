package devicefs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type TrashEntry struct {
	Identity        string    `json:"identity,omitempty"`
	Relative        string    `json:"path"`
	Title           string    `json:"title"`
	DurationSeconds int64     `json:"duration_seconds,omitempty"`
	PublishedAt     time.Time `json:"published_at,omitempty"`
	EnteredAt       time.Time `json:"entered_at"`
}

type TrashState struct {
	Playlist       string       `json:"playlist,omitempty"`
	Entries        []TrashEntry `json:"entries"`
	PendingDeletes []string     `json:"pending_deletes,omitempty"`
}

func (l Layout) TrashStatePath() string {
	return filepath.Join(l.StateDirectory(), "trash.json")
}

func (l Layout) PendingTrashStatePath() string {
	return filepath.Join(l.StateDirectory(), "pending-trash.json")
}

// LoadTrashState prefers a pending state because it records the intended
// retention order if a sync stopped before its manifest was committed.
func (l Layout) LoadTrashState() (TrashState, error) {
	if state, exists, err := l.LoadPendingTrashState(); err != nil {
		return TrashState{}, err
	} else if exists {
		return state, nil
	}
	state, _, err := l.LoadCommittedTrashState()
	return state, err
}

// LoadCommittedTrashState loads the last Trash state covered by the manifest.
func (l Layout) LoadCommittedTrashState() (TrashState, bool, error) {
	if err := RejectSymlink(l.StateDirectory()); err != nil {
		return TrashState{}, false, err
	}
	return loadTrashState(l.TrashStatePath())
}

// LoadPendingTrashState loads the intended state of an interrupted sync.
func (l Layout) LoadPendingTrashState() (TrashState, bool, error) {
	if err := RejectSymlink(l.StateDirectory()); err != nil {
		return TrashState{}, false, err
	}
	return loadTrashState(l.PendingTrashStatePath())
}

func (l Layout) SaveTrashState(state TrashState) error {
	if err := EnsureStateDirectory(l.Root); err != nil {
		return err
	}
	return saveTrashState(l.TrashStatePath(), state)
}

func (l Layout) SavePendingTrashState(state TrashState) error {
	if err := EnsureStateDirectory(l.Root); err != nil {
		return err
	}
	return saveTrashState(l.PendingTrashStatePath(), state)
}

func (l Layout) ClearPendingTrashState() error {
	if err := RejectSymlink(l.StateDirectory()); err != nil {
		return err
	}
	path := l.PendingTrashStatePath()
	if err := RejectSymlink(path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove pending Trash state: %w", err)
	}
	if _, err := os.Stat(filepath.Dir(path)); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("inspect device state directory after clearing pending Trash state: %w", err)
	}
	return syncDirectory(filepath.Dir(path))
}

func loadTrashState(path string) (TrashState, bool, error) {
	if err := RejectSymlink(path); err != nil {
		return TrashState{}, false, err
	}
	if err := checkRegularFileSize(path, maxDeviceJSONSize); err != nil {
		if os.IsNotExist(err) {
			return TrashState{}, false, nil
		}
		return TrashState{}, false, fmt.Errorf("inspect Trash state: %w", err)
	}
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return TrashState{}, false, nil
	}
	if err != nil {
		return TrashState{}, false, fmt.Errorf("read Trash state: %w", err)
	}
	var state TrashState
	if err := json.Unmarshal(content, &state); err != nil {
		return TrashState{}, false, fmt.Errorf("decode Trash state: %w", err)
	}
	if err := validateTrashState(state); err != nil {
		return TrashState{}, false, fmt.Errorf("validate Trash state: %w", err)
	}
	return state, true, nil
}

func saveTrashState(path string, state TrashState) error {
	if err := validateTrashState(state); err != nil {
		return fmt.Errorf("validate Trash state: %w", err)
	}
	content, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode Trash state: %w", err)
	}
	if len(content) > maxDeviceJSONSize {
		return fmt.Errorf("Trash state exceeds %d bytes", maxDeviceJSONSize)
	}
	return writeAtomicIfChanged(path, content, 0o600, "Trash state")
}

func validateTrashState(state TrashState) error {
	if len(state.Entries) > maxManagedPaths {
		return fmt.Errorf("Trash state exceeds %d entries", maxManagedPaths)
	}
	if len(state.PendingDeletes) > maxManagedPaths {
		return fmt.Errorf("Trash pending deletions exceed %d entries", maxManagedPaths)
	}
	if state.Playlist != "" {
		if err := validateOwnedPath(state.Playlist); err != nil {
			return err
		}
		if !strings.HasPrefix(state.Playlist, "Playlists/") || !validPlaylistPath(state.Playlist) {
			return fmt.Errorf("invalid Trash playlist path %q", state.Playlist)
		}
	}
	paths := make(map[string]struct{}, len(state.Entries))
	identities := make(map[string]struct{}, len(state.Entries))
	pendingPaths := make(map[string]struct{}, len(state.PendingDeletes))
	for _, entry := range state.Entries {
		if err := validateOwnedPath(entry.Relative); err != nil {
			return err
		}
		if !strings.HasPrefix(entry.Relative, "Podcasts/") {
			return fmt.Errorf("Trash entry is not podcast audio: %q", entry.Relative)
		}
		if strings.TrimSpace(entry.Title) == "" {
			return fmt.Errorf("Trash entry title is empty for %q", entry.Relative)
		}
		if entry.EnteredAt.IsZero() {
			return fmt.Errorf("Trash entry admission time is empty for %q", entry.Relative)
		}
		if entry.DurationSeconds < 0 {
			return fmt.Errorf("Trash entry duration is negative for %q", entry.Relative)
		}
		if _, exists := paths[entry.Relative]; exists {
			return fmt.Errorf("duplicate Trash entry path %q", entry.Relative)
		}
		paths[entry.Relative] = struct{}{}
		if entry.Identity != "" {
			if _, exists := identities[entry.Identity]; exists {
				return fmt.Errorf("duplicate Trash episode identity")
			}
			identities[entry.Identity] = struct{}{}
		}
	}
	for _, relative := range state.PendingDeletes {
		if err := validateOwnedPath(relative); err != nil {
			return err
		}
		if !strings.HasPrefix(relative, "Podcasts/") {
			return fmt.Errorf("pending Trash deletion is not podcast audio: %q", relative)
		}
		if _, exists := paths[relative]; exists {
			return fmt.Errorf("Trash path is both retained and pending deletion: %q", relative)
		}
		if _, exists := pendingPaths[relative]; exists {
			return fmt.Errorf("duplicate pending Trash deletion %q", relative)
		}
		pendingPaths[relative] = struct{}{}
	}
	return nil
}
