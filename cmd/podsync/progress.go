package main

type progressMilestones struct {
	total   int
	last    int
	started bool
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
	if milestone <= progress.last {
		return 0, false
	}
	progress.last = milestone
	return percent, true
}
