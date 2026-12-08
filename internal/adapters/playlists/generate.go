package playlists

import (
	"fmt"
	"path"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
	"github.com/HansMontana/podsync/internal/domain/playback"
)

func LogicalFeed(cfg curation.Config, current catalog.Catalog, feedID string, playbackStates map[string]playback.State) ([]byte, error) {
	logicalIDs, err := cfg.LogicalFeedIDs(current)
	if err != nil {
		return nil, err
	}
	return LogicalFeedWithResolver(cfg, current, feedID, playbackStates, media.Resolver(logicalIDs))
}

func LogicalFeedWithResolver(cfg curation.Config, current catalog.Catalog, feedID string, playbackStates map[string]playback.State, resolver media.PathResolver) ([]byte, error) {
	episodes, err := curation.FeedForPlaylist(cfg, current, feedID, playbackStates)
	if err != nil {
		return nil, fmt.Errorf("select logical feed %q: %w", feedID, err)
	}
	return M3U(tracksWithResolver(episodes, resolver)), nil
}

func Briefing(cfg curation.Config, current catalog.Catalog, briefingID string, playbackStates map[string]playback.State) ([]byte, error) {
	logicalIDs, err := cfg.LogicalFeedIDs(current)
	if err != nil {
		return nil, err
	}
	return BriefingWithResolver(cfg, current, briefingID, playbackStates, media.Resolver(logicalIDs))
}

func BriefingWithResolver(cfg curation.Config, current catalog.Catalog, briefingID string, playbackStates map[string]playback.State, resolver media.PathResolver) ([]byte, error) {
	plan, err := curation.Build(cfg, current, briefingID, playbackStates)
	if err != nil {
		return nil, fmt.Errorf("build briefing %q: %w", briefingID, err)
	}
	return M3U(tracksWithResolver(plan.Episodes, resolver)), nil
}

func tracks(episodes []catalog.Episode) []Track {
	return tracksWithResolver(episodes, media.Resolver(nil))
}

func tracksWithResolver(episodes []catalog.Episode, resolver media.PathResolver) []Track {
	result := make([]Track, len(episodes))
	for i, current := range episodes {
		result[i] = Track{Episode: current, Path: path.Join("..", resolver.RelativePathFor(current))}
	}
	return result
}
