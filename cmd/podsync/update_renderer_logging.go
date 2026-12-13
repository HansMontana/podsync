package main

import "github.com/HansMontana/podsync/internal/adapters/logging"

func invocationLogFailureDetected(invocation *logging.InvocationLog, fileFailure <-chan struct{}) bool {
	if invocation.FileError() != nil {
		return true
	}
	select {
	case <-fileFailure:
		return true
	default:
		return false
	}
}
