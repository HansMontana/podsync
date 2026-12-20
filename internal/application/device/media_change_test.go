package device

import (
	"errors"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestEpisodeSyncResultFailureErrorSeparatesPreservedMedia(t *testing.T) {
	result := EpisodeSyncResult{
		Skipped:   2,
		Preserved: 1,
		Failures: []EpisodeFailure{
			{Episode: catalog.Episode{Title: "Playable"}, Err: errors.New("HTTP 503"), Preserved: true},
			{Episode: catalog.Episode{Title: "Missing"}, Err: errors.New("HTTP 404")},
		},
	}

	err := result.FailureError()
	if err == nil || !strings.Contains(err.Error(), "2 selected episodes could not be prepared (1 unavailable, 1 preserved)") {
		t.Fatalf("failure summary = %v, want unavailable and preserved counts", err)
	}
	if !strings.Contains(err.Error(), "existing media preserved") {
		t.Fatalf("failure detail omitted preserved media: %v", err)
	}
}

func TestEpisodeFailureWarningUsesPreservedState(t *testing.T) {
	feedNames := map[int64]string{1: "News"}
	for _, test := range []struct {
		name      string
		preserved bool
		finalized bool
		want      string
	}{
		{name: "preserved", preserved: true, want: "Existing media preserved: News: Playable: HTTP 503"},
		{name: "unavailable", finalized: true, want: "Episode unavailable: News: Missing: HTTP 404"},
		{name: "unresolved", want: "Episode preparation incomplete: News: Missing: HTTP 404"},
	} {
		t.Run(test.name, func(t *testing.T) {
			title, reason := "Missing", "HTTP 404"
			if test.preserved {
				title, reason = "Playable", "HTTP 503"
			}
			got := episodeFailureWarning(EpisodeFailure{
				Episode:   catalog.Episode{FeedID: 1, Title: title},
				Err:       errors.New(reason),
				Preserved: test.preserved,
			}, feedNames, test.finalized)
			if got != test.want {
				t.Fatalf("warning = %q, want %q", got, test.want)
			}
		})
	}
}
