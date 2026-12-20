package device

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestEpisodesPreservesPreviousMediaWhenReplacementFails(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	root := t.TempDir()
	resolver := media.Resolver{1: "podcast-1"}
	previous := catalog.Episode{FeedID: 1, GUID: "one", Title: "One", Enclosure: catalog.Enclosure{URL: "https://example.com/previous.ogg", Type: "audio/ogg"}}
	current := previous
	current.Enclosure.URL = server.URL
	relative := resolver.RelativePathFor(current)
	old := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	files := realDeviceFiles()
	oldSignature := mediaSignature(previous)
	if err := files.SaveMediaSignatures(root, map[string]string{relative: oldSignature}); err != nil {
		t.Fatal(err)
	}
	result, err := SyncEpisodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{current}, nil, []string{relative}, nil, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files}, nil, nil, nil)
	if err != nil {
		t.Fatalf("Episodes() returned fatal error for unavailable replacement: %v", err)
	}
	if len(result.Failures) != 1 || !strings.Contains(result.Failures[0].Err.Error(), "404 Not Found") || !result.Failures[0].Preserved {
		t.Fatalf("failed replacement result = %+v, want reported 404 with preserved existing media", result)
	}
	if data, err := os.ReadFile(old); err != nil || string(data) != "old" {
		t.Fatalf("previous media changed after failed replacement: %q, error %v", data, err)
	}
	signatures, err := files.LoadMediaSignatures(root)
	if err != nil || signatures[relative] != oldSignature {
		t.Fatalf("previous delivery signature was not preserved: %v, error %v", signatures, err)
	}
}

func TestSyncEpisodesCancellationLeavesSkippedPreservationUnclassified(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/failed" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "audio/ogg")
		_, _ = writer.Write([]byte("synthetic available media"))
	}))
	defer server.Close()
	root := t.TempDir()
	resolver := media.Resolver{1: "podcast-1"}
	previous := catalog.Episode{FeedID: 1, GUID: "failed", Title: "Failed replacement", Enclosure: catalog.Enclosure{URL: "https://example.com/previous.ogg", Type: "audio/ogg"}}
	failed := previous
	failed.Enclosure.URL = server.URL + "/failed"
	pending := catalog.Episode{FeedID: 1, GUID: "pending", Title: "Pending acquisition", Enclosure: catalog.Enclosure{URL: server.URL + "/pending", Type: "audio/ogg"}}
	failedPath := resolver.RelativePathFor(failed)
	fullPath := filepath.Join(root, filepath.FromSlash(failedPath))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullPath, []byte("existing audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := realDeviceFiles()
	if err := files.SaveMediaSignatures(root, map[string]string{
		failedPath: mediaSignature(previous),
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var warnings []string
	result, err := SyncEpisodes(
		ctx, server.Client(), t.TempDir(), root, []catalog.Episode{failed, pending}, nil,
		[]string{failedPath}, nil, resolver,
		EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files},
		func(_ int, _ int, episode catalog.Episode, _ bool) {
			if episode.GUID == failed.GUID {
				cancel()
			}
		},
		nil,
		func(message string) { warnings = append(warnings, message) },
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted sync error = %v, want cancellation", err)
	}
	if result.Skipped != 1 || result.Preserved != 0 || len(result.Failures) != 1 {
		t.Fatalf("interrupted sync result = %+v, want one unclassified skipped episode", result)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Episode preparation incomplete: Failed replacement:") ||
		strings.Contains(warnings[0], "Episode unavailable:") {
		t.Fatalf("interrupted sync warning classified unresolved media: %v", warnings)
	}
}

func TestEpisodesRejectsUnrequestedPartialResponsePreservesMediaAndRetries(t *testing.T) {
	var complete atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			t.Errorf("unexpected Range request: %q", r.Header.Get("Range"))
		}
		w.Header().Set("Content-Type", "audio/ogg")
		if !complete.Load() {
			w.Header().Set("Content-Range", "bytes 0-12/100")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("partial audio"))
			return
		}
		_, _ = w.Write([]byte("complete audio"))
	}))
	defer server.Close()
	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast-1"}
	previous := catalog.Episode{FeedID: 1, GUID: "one", Title: "One", Enclosure: catalog.Enclosure{URL: "https://example.com/previous.ogg", Type: "audio/ogg"}}
	current := previous
	current.Enclosure.URL = server.URL
	relative := resolver.RelativePathFor(current)
	devicePath := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(devicePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(devicePath, []byte("valid existing media"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := realDeviceFiles()
	previousSignature := mediaSignature(previous)
	if err := files.SaveMediaSignatures(root, map[string]string{relative: previousSignature}); err != nil {
		t.Fatal(err)
	}
	options := EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files}

	result, err := SyncEpisodes(
		context.Background(), server.Client(), staging, root, []catalog.Episode{current}, nil, []string{relative}, nil, resolver, options, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("partial episode sync returned fatal error: %v", err)
	}
	if len(result.Failures) != 1 || !strings.Contains(result.Failures[0].Err.Error(), "206 Partial Content") || !result.Failures[0].Preserved {
		t.Fatalf("partial response result = %+v, want preserved-media failure", result)
	}
	if data, readErr := os.ReadFile(devicePath); readErr != nil || string(data) != "valid existing media" {
		t.Fatalf("existing device media = %q, error=%v", data, readErr)
	}
	if signatures, readErr := files.LoadMediaSignatures(root); readErr != nil || signatures[relative] != previousSignature {
		t.Fatalf("signature after rejected response = %v, error=%v; want previous signature", signatures, readErr)
	}

	complete.Store(true)
	result, err = SyncEpisodes(
		context.Background(), server.Client(), staging, root, []catalog.Episode{current}, nil, []string{relative}, nil, resolver, options, nil, nil, nil,
	)
	if err != nil || len(result.Failures) != 0 || result.Prepared != 1 {
		t.Fatalf("complete retry result = %+v, error=%v", result, err)
	}
	if data, readErr := os.ReadFile(devicePath); readErr != nil || string(data) != "complete audio" {
		t.Fatalf("device media after retry = %q, error=%v", data, readErr)
	}
	if signatures, readErr := files.LoadMediaSignatures(root); readErr != nil || signatures[relative] != mediaSignature(current) {
		t.Fatalf("signature after successful retry = %v, error=%v; want current signature", signatures, readErr)
	}
}

func TestEpisodesContinuesAfterTruncatedEpisodeDownload(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/unavailable" {
			w.Header().Set("Content-Type", "audio/ogg")
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("short audio"))
			return
		}
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	root, staging := t.TempDir(), t.TempDir()
	resolver := media.Resolver{1: "podcast-1"}
	failed := catalog.Episode{FeedID: 1, GUID: "failed", Title: "Unavailable", Enclosure: catalog.Enclosure{URL: server.URL + "/unavailable", Type: "audio/ogg"}}
	successful := catalog.Episode{FeedID: 1, GUID: "successful", Title: "Available", Enclosure: catalog.Enclosure{URL: server.URL + "/available", Type: "audio/ogg"}}
	failedPath, successfulPath := resolver.RelativePathFor(failed), resolver.RelativePathFor(successful)
	playlist := PlaylistFile{Relative: "Playlists/test.m3u8", Content: []byte("#EXTM3U\n#EXTINF:0,Unavailable\n../" + failedPath + "\n#EXTINF:0,Available\n../" + successfulPath + "\n")}
	manifest := PlaylistFile{Relative: "Podsync/managed-files.txt", Content: []byte(failedPath + "\n" + successfulPath + "\nPlaylists/test.m3u8\n")}

	result, err := SyncEpisodes(
		context.Background(), server.Client(), staging, root, []catalog.Episode{failed, successful},
		[]PlaylistFile{playlist, manifest}, nil, nil, resolver,
		EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("partial episode sync returned fatal error: %v", err)
	}
	if result.Selected != 2 || result.Prepared != 1 || result.Skipped != 1 || len(result.Failures) != 1 || result.Failures[0].Episode.GUID != "failed" {
		t.Fatalf("sync result = %+v, want one prepared episode and one reported failure", result)
	}
	if !strings.Contains(result.Failures[0].Err.Error(), "unexpected EOF") {
		t.Fatalf("truncated response failure = %v, want unexpected EOF", result.Failures[0].Err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(successfulPath))); err != nil {
		t.Fatalf("successful episode was not transferred: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(failedPath))); !os.IsNotExist(err) {
		t.Fatalf("failed episode was installed, error: %v", err)
	}
	playlistData, err := os.ReadFile(filepath.Join(root, "Playlists/test.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(playlistData), failedPath) || !strings.Contains(string(playlistData), successfulPath) || strings.Contains(string(playlistData), "#EXTINF:0,Unavailable") {
		t.Fatalf("playlist has unavailable media or lost successful media: %q", playlistData)
	}
	manifestData, err := os.ReadFile(filepath.Join(root, "Podsync/managed-files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(manifestData), failedPath) || !strings.Contains(string(manifestData), successfulPath) {
		t.Fatalf("manifest does not match available media: %q", manifestData)
	}
}
