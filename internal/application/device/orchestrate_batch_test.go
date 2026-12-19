package device

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/media"
)

func TestFinalBatchKeepsNilAndEmptyInputsDistinct(t *testing.T) {
	resolver := media.Resolver{}
	tests := []struct {
		name          string
		playlists     []PlaylistFile
		managed       []string
		wantFinalHook bool
	}{
		{name: "both nil"},
		{name: "empty playlists", playlists: []PlaylistFile{}, wantFinalHook: true},
		{name: "empty managed paths", managed: []string{}, wantFinalHook: true},
		{name: "both empty", playlists: []PlaylistFile{}, managed: []string{}, wantFinalHook: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			var hooks []string
			_, err := SyncEpisodes(
				context.Background(), &http.Client{}, t.TempDir(), root, nil,
				test.playlists, test.managed, nil, resolver,
				EpisodeSyncOptions{
					MediaOps: realMediaOperations(),
					Files:    realDeviceFiles(),
					BeforeFilePlan: func() error {
						hooks = append(hooks, "file plan")
						return nil
					},
					BeforeFinalFilePlan: func() error {
						hooks = append(hooks, "final file plan")
						return nil
					},
				},
				nil, nil, nil,
			)
			if err != nil {
				t.Fatalf("SyncEpisodes() error = %v", err)
			}

			wantHooks := []string{"file plan"}
			if test.wantFinalHook {
				wantHooks = append(wantHooks, "final file plan")
			}
			if !reflect.DeepEqual(hooks, wantHooks) {
				t.Fatalf("hook order = %v, want %v", hooks, wantHooks)
			}
		})
	}
}

func TestFinalBatchModeIsIndependentFromFileInputs(t *testing.T) {
	resolver := media.Resolver{1: "podcast"}
	episode := preparationEpisode("already-on-device")
	result := EpisodeSyncResult{Selected: 1}
	options := EpisodeSyncOptions{
		MediaOps:  realMediaOperations(),
		Files:     realDeviceFiles(),
		ownership: loadMediaOwnership(nil),
	}
	run := episodeSyncRun{
		deviceRoot:          t.TempDir(),
		resolver:            resolver,
		options:             options,
		result:              &result,
		skipped:             make(map[string]struct{}),
		preparationProgress: newPreparationProgress(1, resolver, nil),
	}
	item := &episodePreparation{
		episode:  episode,
		relative: resolver.RelativePathFor(episode),
		action:   PreparationOnDevice,
	}

	if _, err := run.syncEpisodeBatch(context.Background(), episodeSyncBatch{
		items:    []*episodePreparation{item},
		finalize: true,
	}); err != nil {
		t.Fatalf("final batch with nil file inputs returned error: %v", err)
	}
	if result.OnDevice != 1 || result.Prepared != 1 {
		t.Fatalf("final batch result = %+v, want on-device item finalized", result)
	}
}

func TestFinalFilePlanHooksRunInOrderAndPropagateFailures(t *testing.T) {
	filePlanErr := errors.New("file plan hook failed")
	finalFilePlanErr := errors.New("final file plan hook failed")
	tests := []struct {
		name       string
		failAt     string
		wantErr    error
		wantEvents []string
	}{
		{
			name:       "file plan failure",
			failAt:     "file plan",
			wantErr:    filePlanErr,
			wantEvents: []string{"file plan"},
		},
		{
			name:       "final file plan failure",
			failAt:     "final file plan",
			wantErr:    finalFilePlanErr,
			wantEvents: []string{"file plan", "final file plan"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			playlistPath := "Playlists/final.m3u8"
			playlists := []PlaylistFile{{Relative: playlistPath, Content: []byte("#EXTM3U\n")}}
			var events []string
			_, err := SyncEpisodes(
				context.Background(), &http.Client{}, t.TempDir(), root, nil,
				playlists, nil, nil, media.Resolver{},
				EpisodeSyncOptions{
					MediaOps: realMediaOperations(),
					Files:    realDeviceFiles(),
					BeforeFilePlan: func() error {
						events = append(events, "file plan")
						if test.failAt == "file plan" {
							return filePlanErr
						}
						return nil
					},
					BeforeFinalFilePlan: func() error {
						events = append(events, "final file plan")
						if test.failAt == "final file plan" {
							return finalFilePlanErr
						}
						return nil
					},
				},
				nil, nil, nil,
			)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("SyncEpisodes() error = %v, want wrapped %v", err, test.wantErr)
			}
			if !reflect.DeepEqual(events, test.wantEvents) {
				t.Fatalf("hook events = %v, want %v", events, test.wantEvents)
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(playlistPath))); !os.IsNotExist(err) {
				t.Fatalf("playlist was applied after hook failure; stat error = %v", err)
			}
		})
	}
}
