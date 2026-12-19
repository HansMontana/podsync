package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestRealFeedCLIWorkflow(t *testing.T) {
	if os.Getenv("PODSYNC_REAL_FEEDS") != "1" {
		t.Skip("set PODSYNC_REAL_FEEDS=1 to run against live RSS feeds")
	}

	root := t.TempDir()
	configPath := filepath.Join("..", "..", "examples", "daily-briefing.toml")
	expected, err := tomlconfig.Load(configPath)
	if err != nil {
		t.Fatalf("load daily briefing example: %v", err)
	}

	if err := run([]string{"validate-device-config", "-config", configPath}); err != nil {
		t.Fatalf("validate-device-config command failed: %v", err)
	}
	if err := run([]string{"install-device-config", "-device-root", root, "-config", configPath}); err != nil {
		t.Fatalf("install-device-config command failed: %v", err)
	}
	assertDeviceConfig(t, root, expected)

	if err := run([]string{"refresh", "-device-root", root}); err != nil {
		t.Fatalf("refresh command failed: %v", err)
	}

	repository, err := sqlitecatalog.NewReadOnlySQLiteRepository(filepath.Join(root, "Podsync", "podsync.db"))
	if err != nil {
		t.Fatal(err)
	}
	current, err := repository.Load()
	if closeErr := repository.Close(); err != nil {
		t.Fatal(err)
	} else if closeErr != nil {
		t.Fatal(closeErr)
	}
	if len(current.Episodes) == 0 {
		t.Fatal("refresh imported no episodes from live feeds")
	}

	if err := run([]string{"status", "-device-root", root}); err != nil {
		t.Fatalf("status command failed: %v", err)
	}
	if err := run([]string{"sync", "-device-root", root, "-dry-run"}); err != nil {
		t.Fatalf("sync dry-run command failed: %v", err)
	}
}

func assertDeviceConfig(t *testing.T, root string, want curation.Config) {
	t.Helper()

	got, err := tomlconfig.Load(filepath.Join(root, "Podsync", "podsync.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("device config = %+v, want %+v", got, want)
	}
}
