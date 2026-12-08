package main

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	cacheDirectory, err := os.MkdirTemp("", "podsync-test-cache-")
	if err != nil {
		os.Exit(1)
	}
	previousHome, hadHome := os.LookupEnv("HOME")
	if err := os.Setenv("HOME", cacheDirectory); err != nil {
		_ = os.RemoveAll(cacheDirectory)
		os.Exit(1)
	}
	previousCacheDirectory, hadCacheDirectory := os.LookupEnv("XDG_CACHE_HOME")
	if err := os.Setenv("XDG_CACHE_HOME", cacheDirectory); err != nil {
		if hadHome {
			_ = os.Setenv("HOME", previousHome)
		} else {
			_ = os.Unsetenv("HOME")
		}
		_ = os.RemoveAll(cacheDirectory)
		os.Exit(1)
	}
	exitCode := m.Run()
	if hadCacheDirectory {
		_ = os.Setenv("XDG_CACHE_HOME", previousCacheDirectory)
	} else {
		_ = os.Unsetenv("XDG_CACHE_HOME")
	}
	if hadHome {
		_ = os.Setenv("HOME", previousHome)
	} else {
		_ = os.Unsetenv("HOME")
	}
	_ = os.RemoveAll(cacheDirectory)
	os.Exit(exitCode)
}
