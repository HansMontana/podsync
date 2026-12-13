package main

import (
	"fmt"
	"time"

	"charm.land/lipgloss/v2"
)

func (renderer *updateRenderer) Err() error {
	renderer.errMu.RLock()
	defer renderer.errMu.RUnlock()
	return renderer.runErr
}

func (renderer *updateRenderer) Kill() {
	select {
	case <-renderer.done:
		return
	default:
	}
	renderer.outputGate.Close()
	renderer.requestKill()
	timer := time.NewTimer(renderer.shutdownTimeout)
	defer timer.Stop()
	select {
	case <-renderer.done:
	case <-timer.C:
	}
}

func (renderer *updateRenderer) Wait() error {
	timer := time.NewTimer(renderer.shutdownTimeout)
	defer timer.Stop()
	select {
	case <-renderer.done:
		return renderer.Err()
	case <-timer.C:
		select {
		case <-renderer.done:
			return renderer.Err()
		default:
		}
		renderer.outputGate.Close()
		renderer.requestKill()
		if err := renderer.Err(); err != nil {
			return fmt.Errorf("stop progress renderer: %w", err)
		}
		return fmt.Errorf("progress renderer did not shut down")
	}
}

func (renderer *updateRenderer) requestKill() {
	renderer.killOnce.Do(func() {
		go renderer.program.Kill()
	})
}

func (renderer *updateRenderer) restoreColorWriter() {
	renderer.restoredOnce.Do(func() { lipgloss.Writer = renderer.oldWriter })
}

func (renderer *updateRenderer) presentationQuiescent() bool {
	select {
	case <-renderer.done:
		return true
	default:
		return renderer.outputGate.Quiescent()
	}
}
