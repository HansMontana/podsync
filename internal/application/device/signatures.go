package device

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func saveEpisodeSignatures(deviceRoot string, episodes []catalog.Episode, previous map[string]string, options EpisodeSyncOptions, resolver PathResolver) error {
	signatures := make(map[string]string, len(episodes))
	for relative := range options.RetainedPaths {
		if signature, exists := previous[relative]; exists {
			signatures[relative] = signature
		}
	}
	for _, current := range episodes {
		if _, skip := options.SkippedEpisodePaths[current.IdentityKey()]; skip {
			continue
		}
		relative := resolvedEpisodePath(current, resolver, options.EpisodePaths)
		signatures[relative] = mediaSignature(current)
	}
	reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationSignatureSaveStarted})
	err := options.Files.SaveMediaSignatures(deviceRoot, signatures)
	reportPreparation(options.ReportPreparation, PreparationEvent{Stage: PreparationSignatureSaveCompleted, Err: err})
	if err != nil {
		return fmt.Errorf("save media signatures: %w", err)
	}
	return nil
}

func mediaSignature(current catalog.Episode) string {
	value := fmt.Sprintf("%s\x00%s\x00%d", current.Enclosure.URL, current.Enclosure.Type, current.Enclosure.Length)
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
