package main

import (
	"reflect"
	"testing"
)

func TestProgressMilestonesUseTwentyPercentSteps(t *testing.T) {
	progress := newProgressMilestones(1202)
	if percent, ok := progress.Start(); !ok || percent != 0 {
		t.Fatalf("Start() = %d, %v; want initial 0%% milestone", percent, ok)
	}
	var milestones []int
	for completed := 1; completed <= 1202; completed++ {
		if percent, ok := progress.Advance(completed); ok {
			milestones = append(milestones, percent)
		}
	}
	if want := []int{0, 20, 40, 60, 80, 100}; !reflect.DeepEqual(milestones, want) {
		t.Fatalf("milestones = %v, want %v", milestones, want)
	}
}

func TestProgressMilestonesHandleSmallTotalsWithoutDuplicateNotices(t *testing.T) {
	progress := newProgressMilestones(3)
	progress.Start()
	var milestones []int
	for completed := 1; completed <= 3; completed++ {
		if percent, ok := progress.Advance(completed); ok {
			milestones = append(milestones, percent)
		}
	}
	if want := []int{33, 66, 100}; !reflect.DeepEqual(milestones, want) {
		t.Fatalf("milestones = %v, want %v", milestones, want)
	}
}
