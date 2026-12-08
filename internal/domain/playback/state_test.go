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

func TestStateConsumedIncludesSkippedEpisodes(t *testing.T) {
	state := State{Known: true, Skipped: true}
	if state.Played() {
		t.Fatal("skipped state was incorrectly marked as played")
	}
	if !state.Consumed() {
		t.Fatal("skipped state was not marked as consumed")
	}
	if (State{Skipped: true}).Consumed() {
		t.Fatal("unknown skipped state was marked as consumed")
	}
}
