package device

import (
	"fmt"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func plannedMediaDestinations(episodes []catalog.Episode, resolver PathResolver, paths map[string]string) (map[string]catalog.Episode, error) {
	owners := make(map[string]catalog.Episode, len(episodes))
	for _, episode := range episodes {
		if err := claimMediaDestination(owners, resolvedEpisodePath(episode, resolver, paths), episode); err != nil {
			return nil, err
		}
	}
	return owners, nil
}

func claimMediaDestination(owners map[string]catalog.Episode, relative string, episode catalog.Episode) error {
	if owner, exists := owners[relative]; exists {
		if owner.IdentityKey() != episode.IdentityKey() {
			return fmt.Errorf("episodes %q and %q resolve to the same media destination %q", owner.Title, episode.Title, relative)
		}
		return nil
	}
	owners[relative] = episode
	return nil
}
