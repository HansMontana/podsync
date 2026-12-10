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

func (result EpisodeSyncResult) FailureError() error {
	if len(result.Failures) == 0 {
		return nil
	}
	return fmt.Errorf("%d selected episodes unavailable or not fully processed: %w", len(result.Failures), result.Failures[0])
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
