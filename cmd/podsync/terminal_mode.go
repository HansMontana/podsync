package main

import (
	"strconv"
	"strings"
)

func updateRendererEnabled(args []string, quiet, logAvailable, stderrTerminal bool, term string) bool {
	if commandName(args) != "update" || quiet || !logAvailable || !stderrTerminal {
		return false
	}
	if term == "" || strings.EqualFold(term, "dumb") || forceDumbTerminal(args) {
		return false
	}
	return true
}

func forceDumbTerminal(args []string) bool {
	for _, arg := range args {
		if arg == "--dumb-terminal" || arg == "-dumb-terminal" {
			return true
		}
		for _, prefix := range []string{"--dumb-terminal=", "-dumb-terminal="} {
			if strings.HasPrefix(arg, prefix) {
				value, err := strconv.ParseBool(strings.TrimPrefix(arg, prefix))
				return err == nil && value
			}
		}
	}
	return false
}
