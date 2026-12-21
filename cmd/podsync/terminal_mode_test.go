package main

import "testing"

func TestCommandRendererSelectionHonorsTTYAndOverrides(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		quiet        bool
		plain        bool
		logAvailable bool
		stderrTTY    bool
		term         string
		want         bool
	}{
		{name: "interactive update", args: []string{"update"}, logAvailable: true, stderrTTY: true, term: "xterm-256color", want: true},
		{name: "interactive sync", args: []string{"sync"}, logAvailable: true, stderrTTY: true, term: "xterm-256color", want: true},
		{name: "interactive refresh", args: []string{"refresh"}, logAvailable: true, stderrTTY: true, term: "xterm-256color", want: true},
		{name: "interactive verify", args: []string{"verify"}, logAvailable: true, stderrTTY: true, term: "xterm-256color", want: true},
		{name: "sync plain output", args: []string{"sync"}, plain: true, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
		{name: "refresh plain output", args: []string{"refresh"}, plain: true, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
		{name: "verify plain output", args: []string{"verify"}, plain: true, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
		{name: "redirected stderr", args: []string{"update"}, logAvailable: true, term: "xterm-256color"},
		{name: "redirected refresh stderr", args: []string{"refresh"}, logAvailable: true, term: "xterm-256color"},
		{name: "dumb term", args: []string{"update"}, logAvailable: true, stderrTTY: true, term: "dumb"},
		{name: "empty term", args: []string{"update"}, logAvailable: true, stderrTTY: true},
		{name: "plain output", args: []string{"update"}, plain: true, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
		{name: "quiet overrides tty", args: []string{"update"}, quiet: true, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
		{name: "no log disables renderer", args: []string{"update"}, stderrTTY: true, term: "xterm-256color"},
		{name: "short command remains append-only", args: []string{"status"}, logAvailable: true, stderrTTY: true, term: "xterm-256color"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := commandRendererEnabled(test.args, test.quiet, test.plain, test.logAvailable, test.stderrTTY, test.term); got != test.want {
				t.Fatalf("commandRendererEnabled() = %v, want %v", got, test.want)
			}
		})
	}
}
