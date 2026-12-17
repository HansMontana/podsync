package device

func copyDestinationPaths(copies []FileCopy) []string {
	paths := make([]string, len(copies))
	for i, copy := range copies {
		paths[i] = copy.Relative
	}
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
