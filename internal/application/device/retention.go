package device

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func managedPathsForSkippedEpisodes(deviceRoot string, managed []string, skipped map[string]struct{}, files DeviceFiles) ([]string, error) {
	if len(managed) == 0 || len(skipped) == 0 {
		return nil, nil
	}
	markers := make(map[string]struct{}, len(skipped))
	for relative := range skipped {
		if marker := managedPathIdentityMarker(relative); marker != "" {
			markers[marker] = struct{}{}
		}
	}
	if len(markers) == 0 {
		return nil, nil
	}
	kept := make([]string, 0)
	for _, relative := range managed {
		if !strings.HasPrefix(filepath.ToSlash(relative), "Podcasts/") {
			continue
		}
		if _, exists := markers[managedPathIdentityMarker(relative)]; exists {
			path, err := files.SafeDevicePath(deviceRoot, relative, false)
			if err != nil {
				return nil, fmt.Errorf("resolve previously managed episode %q: %w", relative, err)
			}
			info, err := os.Lstat(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("inspect previously managed episode %q: %w", relative, err)
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() == 0 {
				return nil, fmt.Errorf("previously managed episode %q is not a non-empty regular file", relative)
			}
			kept = append(kept, relative)
		}
	}
	return kept, nil
}

func managedPathIdentityMarker(relative string) string {
	name := filepath.Base(filepath.FromSlash(relative))
	marker := strings.LastIndex(name, " -- ")
	if marker < 0 {
		return ""
	}
	return strings.TrimSuffix(name[marker+4:], filepath.Ext(name))
}

// retainManagedManifestPaths places protected paths before the remaining
// manifest. ResolverWithManagedPaths lets later paths win, so replacement
// media stays canonical while the original remains owned for preservation.
func retainManagedManifestPaths(content []byte, retained []string) []byte {
	lines := make([]string, 0)
	seen := make(map[string]struct{}, len(retained))
	for _, relative := range retained {
		if _, exists := seen[relative]; exists {
			continue
		}
		lines = append(lines, relative)
		seen[relative] = struct{}{}
	}
	for _, line := range strings.Split(strings.TrimRight(string(content), "\n"), "\n") {
		relative := strings.TrimSpace(line)
		if relative == "" {
			continue
		}
		if _, exists := seen[relative]; exists {
			continue
		}
		lines = append(lines, relative)
		seen[relative] = struct{}{}
	}
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func retainManagedPathsInManifest(playlists []PlaylistFile, retained []string) []PlaylistFile {
	result := append([]PlaylistFile(nil), playlists...)
	for index := range result {
		if result[index].Relative == "Podsync/managed-files.txt" {
			result[index].Content = retainManagedManifestPaths(result[index].Content, retained)
			break
		}
	}
	return result
}

func filterSkippedPlaylists(playlists []PlaylistFile, skipped map[string]struct{}, retained []string, replacements map[string]string, preserved []PlaylistFile, final bool) []PlaylistFile {
	if len(skipped) == 0 && len(retained) == 0 {
		if len(replacements) == 0 {
			if final {
				return restorePreservedPlaylists(playlists, preserved)
			}
			return playlists
		}
	}
	retainedByIdentity := make(map[string]string, len(retained))
	for _, relative := range retained {
		if marker := managedPathIdentityMarker(relative); marker != "" {
			retainedByIdentity[marker] = relative
		}
	}
	filtered := make([]PlaylistFile, len(playlists))
	copy(filtered, playlists)
	for i := range filtered {
		lines := strings.Split(string(filtered[i].Content), "\n")
		kept := make([]string, 0, len(lines))
		for _, line := range lines {
			path := strings.TrimSpace(line)
			prefix := ""
			if strings.HasPrefix(path, "../") {
				prefix = "../"
			}
			relative := strings.TrimPrefix(path, "../")
			if _, wasSkipped := skipped[relative]; wasSkipped && filtered[i].Relative == "Podsync/managed-files.txt" {
				continue
			}
			if _, remove := skipped[relative]; remove {
				if retainedPath := retainedByIdentity[managedPathIdentityMarker(relative)]; retainedPath != "" && filtered[i].Relative != "Podsync/managed-files.txt" {
					kept = append(kept, prefix+retainedPath)
					continue
				}
				if len(kept) > 0 && strings.HasPrefix(kept[len(kept)-1], "#EXTINF:") {
					kept = kept[:len(kept)-1]
				}
				continue
			}
			if replacement := replacements[relative]; replacement != "" {
				line = prefix + replacement
			}
			kept = append(kept, line)
		}
		if filtered[i].Relative == "Podsync/managed-files.txt" {
			filtered[i].Content = []byte(strings.Join(kept, "\n"))
			continue
		}
		filtered[i].Content = []byte(strings.Join(kept, "\n"))
	}
	if final {
		filtered = restorePreservedPlaylists(filtered, preserved)
	}
	return filtered
}

func restorePreservedPlaylists(playlists, preserved []PlaylistFile) []PlaylistFile {
	result := append([]PlaylistFile(nil), playlists...)
	for _, keep := range preserved {
		found := false
		for i := range result {
			if result[i].Relative != keep.Relative {
				continue
			}
			result[i].Content = append([]byte(nil), keep.Content...)
			found = true
			break
		}
		if !found {
			keep.Content = append([]byte(nil), keep.Content...)
			result = append(result, keep)
		}
	}
	return result
}

func excludeCopyDestinations(paths []string, copies []FileCopy) []string {
	if len(paths) == 0 || len(copies) == 0 {
		return paths
	}
	destinations := make(map[string]struct{}, len(copies))
	for _, copy := range copies {
		destinations[copy.Relative] = struct{}{}
	}
	result := make([]string, 0, len(paths))
	for _, relative := range paths {
		if _, replaced := destinations[relative]; !replaced {
			result = append(result, relative)
		}
	}
	return result
}
