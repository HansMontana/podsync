package main

import (
	"flag"
	"strings"
)

func parserVisibleHelpOption(flags *flag.FlagSet, args []string) bool {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" || !strings.HasPrefix(arg, "-") || arg == "-" {
			return false
		}
		if isHelpOption(arg) {
			return true
		}
		item, _, hasValue := registeredOption(flags, arg)
		if item != nil && !hasValue && flagTakesValue(item) && index+1 < len(args) && args[index+1] != "--" {
			index++
		}
	}
	return false
}
