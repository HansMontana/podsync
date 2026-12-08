package device

import "github.com/HansMontana/podsync/internal/domain/catalog"

func pendingManagedPaths(episodes []catalog.Episode, playlists []PlaylistFile, resolver PathResolver, preserve []string) []string {
	paths := make([]string, 0, len(episodes)+len(playlists)+len(preserve))
	for _, current := range episodes {
		paths = append(paths, resolver.RelativePathFor(current))
	}
	for _, playlist := range playlists {
		if playlist.Relative != "Podsync/managed-files.txt" {
			paths = append(paths, playlist.Relative)
		}
	}
	paths = appendUniquePaths(paths, preserve)
	return paths
}

func appendUniquePaths(paths, additions []string) []string {
	result := append([]string(nil), paths...)
	seen := make(map[string]struct{}, len(result)+len(additions))
	for _, path := range result {
		seen[path] = struct{}{}
	}
	for _, path := range additions {
		if _, exists := seen[path]; exists {
			continue
		}
		result = append(result, path)
		seen[path] = struct{}{}
	}
	return result
}
