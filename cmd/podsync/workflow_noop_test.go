package main

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/sqlitecatalog"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestNoopSyncDoesNotRewriteUnchangedCatalog(t *testing.T) {
	root := t.TempDir()
	layout := devicefs.Layout{Root: root}
	cfg := curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}}
	if err := tomlconfig.Save(layout.ConfigPath(), cfg); err != nil {
		t.Fatal(err)
	}
	repository, err := sqlitecatalog.NewSQLiteRepository(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.Save(catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, Name: "news", URL: "https://example.com/news.xml"}}}); err != nil {
		_ = repository.Close()
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}
	databaseBefore, err := os.ReadFile(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	infoBefore, err := os.Stat(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sync", "-device-root", root}); err != nil {
		t.Fatalf("repeat sync failed: %v", err)
	}
	databaseAfter, err := os.ReadFile(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	infoAfter, err := os.Stat(layout.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(databaseBefore, databaseAfter) || !infoBefore.ModTime().Equal(infoAfter.ModTime()) {
		t.Fatal("no-op sync rewrote the unchanged catalog database")
	}
}

func TestNoopSyncConfigurationRecoveryDoesNotRewriteUnchangedCatalog(t *testing.T) {
	root := t.TempDir()
	layout := devicefs.Layout{Root: root}
	cfg := curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}}
	if err := tomlconfig.Save(layout.PendingSyncConfigPath(), cfg); err != nil {
		t.Fatal(err)
	}
	repository := &countingCatalogRepository{state: catalog.Catalog{
		Feeds: []catalog.Feed{{ID: 1, Name: "news", URL: "https://example.com/news.xml"}},
	}}
	if err := recoverPendingSyncConfig(layout, repository, nil); err != nil {
		t.Fatal(err)
	}
	if repository.saves != 0 {
		t.Fatalf("no-op sync configuration recovery saved the catalog %d times", repository.saves)
	}
	if _, err := tomlconfig.Load(layout.ConfigPath()); err != nil {
		t.Fatalf("recovered device configuration is missing: %v", err)
	}
	if _, err := os.Stat(layout.PendingSyncConfigPath()); !os.IsNotExist(err) {
		t.Fatalf("pending configuration remains, error %v", err)
	}
}

func TestReconcileStateDoesNotSaveWhenAllSourcesExist(t *testing.T) {
	repository := &countingCatalogRepository{state: catalog.Catalog{
		Feeds: []catalog.Feed{{ID: 1, Name: "news", URL: "https://example.com/news.xml"}},
	}}
	cfg := curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}}
	if err := reconcileState(repository, cfg); err != nil {
		t.Fatal(err)
	}
	if repository.saves != 0 {
		t.Fatalf("reconcile saved the unchanged catalog %d times", repository.saves)
	}
}

func TestReconcileStateSavesWhenItAddsSources(t *testing.T) {
	repository := &countingCatalogRepository{state: catalog.Catalog{
		Feeds: []catalog.Feed{{ID: 1, Name: "news", URL: "https://example.com/news.xml"}},
	}}
	cfg := curation.Config{Sources: []curation.SourceFeed{
		{ID: "news", URL: "https://example.com/news.xml"},
		{ID: "sports", URL: "https://example.com/sports.xml"},
	}}
	if err := reconcileState(repository, cfg); err != nil {
		t.Fatal(err)
	}
	if repository.saves != 1 || len(repository.state.Feeds) != 2 {
		t.Fatalf("reconcile saves=%d feeds=%d, want one save and two feeds", repository.saves, len(repository.state.Feeds))
	}
}

func TestReconcileStateTimingsSeparateLoadValidationAndOptionalSave(t *testing.T) {
	cases := []struct {
		name     string
		config   curation.Config
		wantSave bool
	}{
		{
			name:   "unchanged sources",
			config: curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}},
		},
		{
			name: "new source",
			config: curation.Config{Sources: []curation.SourceFeed{
				{ID: "news", URL: "https://example.com/news.xml"},
				{ID: "sports", URL: "https://example.com/sports.xml"},
			}},
			wantSave: true,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			repository := &delayedCatalogRepository{
				state: catalog.Catalog{Feeds: []catalog.Feed{{ID: 1, Name: "news", URL: "https://example.com/news.xml"}}},
				delay: 2 * time.Millisecond,
			}
			timings, err := reconcileStateWithTimings(repository, test.config)
			if err != nil {
				t.Fatal(err)
			}
			if timings.CatalogLoad < time.Millisecond {
				t.Fatalf("catalog load timing = %s, want a measured delay", timings.CatalogLoad)
			}
			if timings.SaveAttempted != test.wantSave {
				t.Fatalf("save attempted=%v saves=%d, want save=%v", timings.SaveAttempted, repository.saves, test.wantSave)
			}
			if test.wantSave && timings.CatalogSave < time.Millisecond {
				t.Fatalf("save duration = %s, want measured save", timings.CatalogSave)
			}
			wantSaveCalls := 0
			if test.wantSave {
				wantSaveCalls = 1
			}
			if repository.saves != wantSaveCalls {
				t.Fatalf("save calls = %d, want save=%v", repository.saves, test.wantSave)
			}
		})
	}
}

type delayedCatalogRepository struct {
	state catalog.Catalog
	delay time.Duration
	saves int
}

func (repository *delayedCatalogRepository) Load() (catalog.Catalog, error) {
	time.Sleep(repository.delay)
	return repository.state, nil
}

func (repository *delayedCatalogRepository) Save(state catalog.Catalog) error {
	time.Sleep(repository.delay)
	repository.saves++
	repository.state = state
	return nil
}

func (*delayedCatalogRepository) Close() error { return nil }

func TestRecoverPendingSyncConfigSkipsUnchangedCatalogSave(t *testing.T) {
	layout := devicefs.Layout{Root: t.TempDir()}
	cfg := curation.Config{Sources: []curation.SourceFeed{{ID: "news", URL: "https://example.com/news.xml"}}}
	if err := tomlconfig.Save(layout.PendingSyncConfigPath(), cfg); err != nil {
		t.Fatal(err)
	}
	repository := &countingCatalogRepository{state: catalog.Catalog{
		Feeds: []catalog.Feed{{ID: 1, Name: "news", URL: "https://example.com/news.xml"}},
	}}
	if err := recoverPendingSyncConfig(layout, repository, nil); err != nil {
		t.Fatal(err)
	}
	if repository.saves != 0 {
		t.Fatalf("pending config recovery saved the unchanged catalog %d times", repository.saves)
	}
	if _, err := os.Stat(layout.PendingSyncConfigPath()); !os.IsNotExist(err) {
		t.Fatalf("pending config was not cleared, error %v", err)
	}
	if _, err := tomlconfig.Load(layout.ConfigPath()); err != nil {
		t.Fatalf("recovered device configuration is missing: %v", err)
	}
}

type countingCatalogRepository struct {
	state catalog.Catalog
	saves int
}

func (repository *countingCatalogRepository) Load() (catalog.Catalog, error) {
	return repository.state, nil
}

func (repository *countingCatalogRepository) Save(state catalog.Catalog) error {
	repository.saves++
	repository.state = state
	return nil
}

func (*countingCatalogRepository) Close() error { return nil }
