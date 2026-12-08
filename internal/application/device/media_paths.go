package device

import (
	"path/filepath"
	"strings"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func isMP3(current catalog.Episode, relative string) bool {
	if extension := filepath.Ext(relative); extension != "" {
		return strings.EqualFold(extension, ".mp3")
	}
	return strings.EqualFold(strings.TrimSpace(current.Enclosure.Type), "audio/mpeg")
}

func resolvedEpisodePath(current catalog.Episode, resolver PathResolver, paths map[string]string) string {
	if relative := paths[current.IdentityKey()]; relative != "" {
		return relative
	}
	return resolver.RelativePathFor(current)
}

func downloadedPath(resolver PathResolver, current catalog.Episode, downloaded deviceport.DownloadedMedia) (string, error) {
	if downloaded.Extension == "" {
		return resolver.SourcePathFor(current), nil
	}
	return resolver.PathForExtension(current, downloaded.Extension)
}

func recordDownloadedPath(options EpisodeSyncOptions, resolver PathResolver, current catalog.Episode, previous, actual string) {
	if actual == resolver.SourcePathFor(current) {
		delete(options.EpisodePaths, current.IdentityKey())
	} else {
		options.EpisodePaths[current.IdentityKey()] = actual
	}
	if previous != actual {
		options.PathReplacements[previous] = actual
	}
}

func reconcileSkippedEpisodePaths(options EpisodeSyncOptions, skipped map[string]struct{}, retained []string) {
	retainedByIdentity := make(map[string]string, len(retained))
	for _, relative := range retained {
		marker := managedPathIdentityMarker(relative)
		if marker != "" {
			retainedByIdentity[marker] = relative
		}
	}
	for identity, relative := range options.SkippedEpisodePaths {
		marker := managedPathIdentityMarker(relative)
		if _, wasSkipped := skipped[relative]; !wasSkipped {
			continue
		}
		if retainedPath := retainedByIdentity[marker]; retainedPath != "" {
			options.EpisodePaths[identity] = retainedPath
		} else {
			delete(options.EpisodePaths, identity)
		}
	}
}
