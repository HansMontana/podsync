package playback

import (
	"testing"
	"time"
)

func TestStatePlayedUsesLogEvidenceBeforeTagCacheCount(t *testing.T) {
	tests := []struct {
		name  string
		state State
		want  bool
	}{
		{name: "unknown with count", state: State{PlayCount: 1}, want: false},
		{name: "known with no count", state: State{Known: true}, want: false},
		{name: "known with negative count", state: State{Known: true, PlayCount: -1}, want: false},
		{name: "known with count", state: State{Known: true, PlayCount: 1, LastPlayed: time.Unix(1, 0)}, want: true},
		{name: "partial log overrides positive tagcache count", state: State{Known: true, PlayCount: 3, LogKnown: true, Skipped: true}, want: false},
		{name: "any completed log session counts despite later partial log", state: State{Known: true, PlayCount: 3, LogKnown: true, LogCompleted: true, Skipped: true}, want: true},
		{name: "complete log counts without tagcache record", state: State{Known: true, LogKnown: true, LogCompleted: true}, want: true},
		{name: "partial log without tagcache count", state: State{Known: true, LogKnown: true, Skipped: true}, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.state.Played(); got != test.want {
				t.Fatalf("Played() = %t, want %t for %+v", got, test.want, test.state)
			}
		})
	}
}

func TestStatePlayedAndConsumedRemainDistinct(t *testing.T) {
	tests := []struct {
		name     string
		state    State
		played   bool
		consumed bool
	}{
		{name: "unknown skipped evidence", state: State{Skipped: true}},
		{name: "known untouched", state: State{Known: true}},
		{name: "tagcache count", state: State{Known: true, PlayCount: 1}, played: true, consumed: true},
		{name: "partial log", state: State{Known: true, LogKnown: true, Skipped: true}, consumed: true},
		{name: "partial log overrides tagcache played", state: State{Known: true, PlayCount: 3, LogKnown: true, Skipped: true}, consumed: true},
		{name: "completed log with no count or skip", state: State{Known: true, LogKnown: true, LogCompleted: true}, played: true},
		{name: "completed log and count", state: State{Known: true, PlayCount: 1, LogKnown: true, LogCompleted: true}, played: true, consumed: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.state.Played(); got != test.played {
				t.Errorf("Played() = %t, want %t", got, test.played)
			}
			if got := test.state.Consumed(); got != test.consumed {
				t.Errorf("Consumed() = %t, want %t", got, test.consumed)
			}
		})
	}
}
