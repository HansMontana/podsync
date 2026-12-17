package device

import (
	"errors"
	"fmt"

	"github.com/HansMontana/podsync/internal/application/deviceport"
)

type mediaOwnership struct {
	managedPaths         []string
	paths                map[string]struct{}
	pendingPlaylistPaths []string
}

func loadMediaOwnership(root string, managed []string, playlists, preserved []PlaylistFile, files DeviceFiles) (mediaOwnership, error) {
	pending, err := files.LoadPendingManagedPaths(root)
	if err != nil {
		return mediaOwnership{}, fmt.Errorf("load pending episode ownership: %w", err)
	}
	ownership := mediaOwnership{managedPaths: appendUniquePaths(managed, pending)}
	ownership.paths = make(map[string]struct{}, len(ownership.managedPaths))
	for _, relative := range ownership.managedPaths {
		ownership.paths[relative] = struct{}{}
	}
	for _, playlist := range playlists {
		if playlist.Relative != "Podsync/managed-files.txt" {
			ownership.pendingPlaylistPaths = appendUniquePaths(ownership.pendingPlaylistPaths, []string{playlist.Relative})
		}
	}
	for _, playlist := range preserved {
		ownership.pendingPlaylistPaths = appendUniquePaths(ownership.pendingPlaylistPaths, []string{playlist.Relative})
	}
	return ownership, nil
}

func allowReplacingOwnedMedia(plan FilePlan, copies []FileCopy, owned map[string]struct{}) FilePlan {
	for _, copy := range copies {
		if _, exists := owned[copy.Relative]; exists {
			plan.ReplaceablePaths = appendUniquePaths(plan.ReplaceablePaths, []string{copy.Relative})
		}
	}
	return plan
}

func preparePendingOwnership(root string, copies []FileCopy, keep, preserve, pendingPlaylists []string, playlists []PlaylistFile, files DeviceFiles) ([]string, func() error, error) {
	previous, err := files.LoadPendingManagedPaths(root)
	if err != nil {
		return nil, nil, fmt.Errorf("load pending output ownership: %w", err)
	}
	additions := copyDestinationPaths(copies)
	additions = appendUniquePaths(additions, keep)
	additions = appendUniquePaths(additions, preserve)
	additions = appendUniquePaths(additions, pendingPlaylists)
	for _, playlist := range playlists {
		if playlist.Relative != "Podsync/managed-files.txt" {
			additions = appendUniquePaths(additions, []string{playlist.Relative})
		}
	}
	if len(additions) == 0 {
		return previous, func() error { return nil }, nil
	}
	if err := files.SavePendingManagedPaths(root, appendUniquePaths(previous, additions)); err != nil {
		return nil, nil, fmt.Errorf("save pending output ownership: %w", err)
	}
	return previous, func() error {
		return files.SavePendingManagedPaths(root, previous)
	}, nil
}

func validateMediaCopies(root string, copies []FileCopy, ownership map[string]struct{}, files DeviceFiles) error {
	for _, copy := range copies {
		if _, err := inspectMediaDestination(root, copy.Relative, ownership, files); err != nil {
			return fmt.Errorf("validate media destination: %w", err)
		}
	}
	return nil
}

func rollbackPendingAfterUnmanagedCollision(err error, root string, copies []FileCopy, previouslyOwned map[string]struct{}, pendingBefore []string, files DeviceFiles) error {
	var collision *deviceport.UnmanagedMediaDestinationError
	if !errors.As(err, &collision) {
		return nil
	}
	pending := pendingBefore
	if !collision.BeforeMutation {
		for _, copy := range copies {
			if copy.Relative == collision.Relative {
				break
			}
			if _, owned := previouslyOwned[copy.Relative]; !owned {
				pending = appendUniquePaths(pending, []string{copy.Relative})
			}
		}
	}
	return files.SavePendingManagedPaths(root, pending)
}
