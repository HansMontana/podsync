package playback

import "time"

// State contains the playback information used by domain decisions.
// Unknown state is intentionally treated as unplayed.
type State struct {
	Known        bool
	PlayCount    int
	LastPlayed   time.Time
	Skipped      bool
	LogKnown     bool // At least one matching playback-log record is available.
	LogCompleted bool // At least one matching log session crossed the completion threshold.
}

// Played trusts a completed log session when log evidence exists, otherwise
// it falls back to the TagCache play count.
func (s State) Played() bool {
	if !s.Known {
		return false
	}
	if s.LogKnown {
		return s.LogCompleted
	}
	return s.PlayCount > 0
}

// Consumed reports known episodes with a positive TagCache count or a skipped
// playback-log session. Unlike Played, it does not apply playback-log
// completion precedence over TagCache counts: partial listening consumes a
// briefing slot even when it does not make the episode played.
func (s State) Consumed() bool {
	return s.Known && (s.PlayCount > 0 || s.Skipped)
}
