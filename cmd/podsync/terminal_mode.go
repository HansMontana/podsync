package main

import "strings"

func updateRendererEnabled(args []string, quiet, plain, logAvailable, stderrTerminal bool, term string) bool {
	if commandName(args) != "update" || quiet || plain || !logAvailable || !stderrTerminal {
		return false
	}
	if term == "" || strings.EqualFold(term, "dumb") {
		return false
	}
	return true
}
