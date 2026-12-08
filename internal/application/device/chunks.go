package device

import (
	"fmt"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func missingEpisodeChunks(deviceRoot string, episodes []catalog.Episode, resolver PathResolver, signatures map[string]string, files DeviceFiles) ([][]catalog.Episode, error) {
	var chunks [][]catalog.Episode
	var chunk []catalog.Episode
	var chunkBytes int64

	flush := func() {
		if len(chunk) > 0 {
			chunks = append(chunks, chunk)
			chunk = nil
			chunkBytes = 0
		}
	}
	for _, current := range episodes {
		relative := resolver.RelativePathFor(current)
		exists, err := reusableFile(deviceRoot, relative, resolver.SourcePathFor(current), current, signatures, files)
		if err != nil {
			return nil, fmt.Errorf("inspect existing episode %q: %w", current.Title, err)
		}
		if exists {
			continue
		}

		size := current.Enclosure.Length
		if len(chunk) >= chunkEpisodeLimit || (size > 0 && chunkBytes > 0 && chunkBytes+size > chunkTargetBytes) {
			flush()
		}
		chunk = append(chunk, current)
		if size > 0 {
			chunkBytes += size
		}
	}
	flush()
	return chunks, nil
}
