package device

import (
	"fmt"
	"strings"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

type EpisodeSyncResult struct {
	MediaChanged bool
	Selected     int
	Prepared     int
	OnDevice     int
	Repaired     int
	FromCache    int
	Downloaded   int
	Transferred  int
	Skipped      int
	Preserved    int
	Failures     []EpisodeFailure
}

type EpisodeFailure struct {
	Episode   catalog.Episode
	Err       error
	Preserved bool
}

func (failure EpisodeFailure) Error() string {
	if failure.Preserved {
		return fmt.Sprintf("episode %q: %v; existing media preserved", failure.Episode.Title, failure.Err)
	}
	return fmt.Sprintf("episode %q: %v", failure.Episode.Title, failure.Err)
}

func episodeFailureWarning(failure EpisodeFailure, feedNames map[int64]string, finalized bool) string {
	label := strings.TrimSpace(failure.Episode.Title)
	if label == "" {
		label = strings.TrimSpace(failure.Episode.GUID)
	}
	if label == "" {
		label = strings.TrimSpace(failure.Episode.Enclosure.URL)
	}
	if label == "" {
		label = "Unknown episode"
	}
	if name := strings.Join(strings.Fields(feedNames[failure.Episode.FeedID]), " "); name != "" {
		label = name + ": " + label
	}
	if failure.Preserved {
		return fmt.Sprintf("Existing media preserved: %s: %v", label, failure.Err)
	}
	if !finalized {
		return fmt.Sprintf("Episode preparation incomplete: %s: %v", label, failure.Err)
	}
	return fmt.Sprintf("Episode unavailable: %s: %v", label, failure.Err)
}

func (result EpisodeSyncResult) FailureError() error {
	if len(result.Failures) == 0 {
		return nil
	}
	unavailable := len(result.Failures) - result.Preserved
	return fmt.Errorf("%d selected episodes could not be prepared (%d unavailable, %d preserved): %w",
		len(result.Failures), unavailable, result.Preserved, result.Failures[0])
}

func mediaChanged(plan FilePlan) bool {
	if len(plan.Copies) > 0 {
		return true
	}
	for _, relative := range plan.Deletes {
		if strings.HasPrefix(relative, "Podcasts/") {
			return true
		}
	}
	return false
}

func prepareMediaMutation(plan FilePlan, options EpisodeSyncOptions) error {
	if !mediaChanged(plan) || options.BeforeMediaMutation == nil {
		return nil
	}
	if err := options.BeforeMediaMutation(); err != nil {
		return fmt.Errorf("prepare media mutation: %w", err)
	}
	return nil
}
