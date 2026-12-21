package main

import "strings"

func commandRendererEnabled(args []string, quiet, plain, logAvailable, stderrTerminal bool, term string) bool {
	command := commandName(args)
	if (command != "refresh" && command != "update" && command != "sync" && command != "verify") || quiet || plain || !logAvailable || !stderrTerminal {
		return false
	}
	if term == "" || strings.EqualFold(term, "dumb") {
		return false
	}
	return true
}
