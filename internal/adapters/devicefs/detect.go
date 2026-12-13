package devicefs

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sort"
)

var ErrNoDevice = errors.New("no podsync device detected")

// ResolveRoot returns an explicit root or detects one mounted in a standard
// user mount location.
func ResolveRoot(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}

	candidates, err := PotentialRoots()
	if err != nil {
		return "", err
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("%w; configure device.root in the host config or pass -device-root PATH", ErrNoDevice)
	}
	if len(candidates) > 1 {
		return "", fmt.Errorf("multiple possible podsync devices detected: %v; pass -device-root PATH", candidates)
	}
	return candidates[0], nil
}

// PotentialRoots lists podsync device roots in the standard user mount
// locations. It intentionally returns all matches so callers can validate
// host-only paths even when normal root resolution would be ambiguous.
func PotentialRoots() ([]string, error) {
	candidates, err := entriesInUserMounts()
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, candidate := range candidates {
		if looksLikeDeviceRoot(candidate) {
			roots = append(roots, candidate)
		}
	}
	sort.Strings(roots)
	return roots, nil
}

func entriesInUserMounts() ([]string, error) {
	currentUser, err := user.Current()
	if err != nil {
		return nil, fmt.Errorf("detect mounted device: identify current user: %w", err)
	}
	parents := []string{
		filepath.Join("/media", currentUser.Username),
		filepath.Join("/run/media", currentUser.Username),
		"/Volumes",
	}
	var candidates []string
	for _, parent := range parents {
		entries, readErr := os.ReadDir(parent)
		if os.IsNotExist(readErr) {
			continue
		}
		if readErr != nil {
			return nil, fmt.Errorf("inspect mount directory %q: %w", parent, readErr)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			candidate := filepath.Join(parent, entry.Name())
			info, err := os.Lstat(candidate)
			if err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
				candidates = append(candidates, candidate)
			}
		}
	}
	sort.Strings(candidates)
	return candidates, nil
}

func looksLikeDeviceRoot(root string) bool {
	stateDirectory := filepath.Join(root, "Podsync")
	stateInfo, err := os.Lstat(stateDirectory)
	if err != nil || !stateInfo.IsDir() || stateInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	databaseInfo, err := os.Lstat(filepath.Join(stateDirectory, "podsync.db"))
	return err == nil && databaseInfo.Mode().IsRegular()
}
