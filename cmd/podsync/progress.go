package main

import "fmt"

type progressMilestones struct {
	total    int
	last     int
	started  bool
	advanced bool
}

func newProgressMilestones(total int) progressMilestones {
	return progressMilestones{total: total}
}

func (progress *progressMilestones) Start() (int, bool) {
	if progress.total <= 0 || progress.started {
		return 0, false
	}
	progress.started = true
	return 0, true
}

func (progress *progressMilestones) Advance(completed int) (int, bool) {
	if progress.total <= 0 || completed <= 0 {
		return 0, false
	}
	if !progress.started {
		progress.Start()
	}
	if completed > progress.total {
		completed = progress.total
	}
	percent := int(int64(completed) * 100 / int64(progress.total))
	milestone := percent / 20 * 20
	if completed == progress.total {
		milestone = 100
	}
	first := !progress.advanced
	progress.advanced = true
	if !first && milestone <= progress.last {
		return 0, false
	}
	if milestone > progress.last {
		progress.last = milestone
	}
	return percent, true
}

func progressCount(completed, total, percent int) string {
	if percent <= 0 {
		return fmt.Sprintf("%d/%d (<1%%)", completed, total)
	}
	return fmt.Sprintf("%d/%d (%d%%)", completed, total, percent)
}
