package device

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestSignatureCheckpointFailureStopsBeforeOwnershipAndFinalization(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	root := t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	episode := catalog.Episode{
		FeedID: 1,
		GUID:   "episode-after-signature-failure",
		Title:  "Episode",
		Enclosure: catalog.Enclosure{
			URL:    server.URL,
			Type:   "audio/ogg",
			Length: 5,
		},
	}
	relative := resolver.RelativePathFor(episode)
	playlistPath := "Playlists/podcast.m3u8"
	playlists := []PlaylistFile{
		{Relative: playlistPath, Content: []byte("#EXTM3U\n#EXTINF:0,Episode\n../" + relative + "\n")},
		{Relative: "Podsync/managed-files.txt", Content: []byte(relative + "\n" + playlistPath + "\n")},
	}
	files := &failOnceMediaSignatureSave{DeviceFiles: realDeviceFiles(), fail: true}
	firstErr := Episodes(
		context.Background(), server.Client(), t.TempDir(), root,
		[]catalog.Episode{episode}, playlists, nil, resolver,
		EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files},
	)
	if firstErr == nil || !errors.Is(firstErr, errInjectedSignatureSave) {
		t.Fatalf("first sync error = %v, want injected signature save error", firstErr)
	}

	layout := devicefs.Layout{Root: root}
	managed, err := layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if containsPath(managed, relative) || containsPath(managed, playlistPath) {
		t.Fatalf("ownership committed after signature checkpoint failure: %v", managed)
	}
	if pending, err := layout.LoadPendingManagedPaths(); err != nil || len(pending) != 0 {
		t.Fatalf("signature checkpoint failure created pending ownership: %v, error %v", pending, err)
	}
	installed := filepath.Join(root, filepath.FromSlash(relative))
	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("installed media missing after signature failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(playlistPath))); !os.IsNotExist(err) {
		t.Fatalf("playlist finalized after signature checkpoint failure, stat error %v", err)
	}
	signatures, err := layout.LoadMediaSignatures()
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := signatures[relative]; exists {
		t.Fatalf("failed signature checkpoint was reported as durable: %v", signatures)
	}
	managed, err = layout.LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	retryErr := Episodes(context.Background(), server.Client(), t.TempDir(), root,
		[]catalog.Episode{episode}, playlists, managed, resolver,
		EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()})
	var collision *deviceport.UnmanagedMediaDestinationError
	if !errors.As(retryErr, &collision) || collision.Relative != relative {
		t.Fatalf("retry after signature-write error = %v, want refusal of uncommitted published media", retryErr)
	}
	if files.calls != 1 {
		t.Fatalf("signature save calls after checkpoint failure = %d, want no final save attempt", files.calls)
	}
	if requests != 1 {
		t.Fatalf("download requests=%d after uncommitted signature checkpoint; want 1", requests)
	}
}

func TestOwnedReplacementMarkerForcesReacquisitionAfterSignatureSaveFailure(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("new media"))
	}))
	defer server.Close()

	root := t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	oldEpisode := catalog.Episode{FeedID: 1, GUID: "replacement-marker", Title: "Episode", Enclosure: catalog.Enclosure{URL: "https://example.com/old.ogg", Type: "audio/ogg"}}
	current := oldEpisode
	current.Enclosure.URL = server.URL
	relative := resolver.RelativePathFor(current)
	destination := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("old media"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := &failMediaSignatureSaveFrom{DeviceFiles: realDeviceFiles(), failFrom: 3, fail: errInjectedSignatureSave}
	if err := files.SaveCommittedManagedPaths(root, []string{relative}); err != nil {
		t.Fatal(err)
	}
	if err := files.SaveMediaSignatures(root, map[string]string{relative: mediaSignature(oldEpisode)}); err != nil {
		t.Fatal(err)
	}
	err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{current}, nil, []string{relative}, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files})
	if !errors.Is(err, errInjectedSignatureSave) {
		t.Fatalf("first replacement error = %v, want signature persistence failure", err)
	}
	if content, readErr := os.ReadFile(destination); readErr != nil || string(content) != "new media" {
		t.Fatalf("replacement after failed signature persistence = %q, read error %v", content, readErr)
	}
	signatures, err := files.LoadMediaSignatures(root)
	if err != nil {
		t.Fatal(err)
	}
	if signatures[relative] != mediaSignaturePendingReplacement {
		t.Fatalf("replacement marker = %q, want %q", signatures[relative], mediaSignaturePendingReplacement)
	}

	if err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{current}, nil, []string{relative}, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}); err != nil {
		t.Fatalf("retry after replacement marker failed: %v", err)
	}
	if requests != 2 {
		t.Fatalf("network requests = %d, want retry to reacquire marked replacement", requests)
	}
	signatures, err = (devicefs.Layout{Root: root}).LoadMediaSignatures()
	if err != nil || signatures[relative] != mediaSignature(current) {
		t.Fatalf("replacement signature = %v, error %v", signatures, err)
	}
}

func TestEpisodesDoesNotCommitOwnershipWhenDeviceRunsOutOfSpaceBeforePublication(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	root := t.TempDir()
	staging := t.TempDir()
	resolver := media.Resolver{1: "podcast"}
	episode := catalog.Episode{
		FeedID: 1,
		GUID:   "episode-device-full",
		Title:  "Episode",
		Enclosure: catalog.Enclosure{
			URL:    server.URL,
			Type:   "audio/ogg",
			Length: 5,
		},
	}
	relative := resolver.RelativePathFor(episode)
	playlistPath := "Playlists/podcast.m3u8"
	playlists := []PlaylistFile{
		{Relative: playlistPath, Content: []byte("#EXTM3U\n#EXTINF:0,Episode\n../" + relative + "\n")},
		{Relative: "Podsync/managed-files.txt", Content: []byte(relative + "\n" + playlistPath + "\n")},
	}
	files := &noSpaceFilePlan{DeviceFiles: realDeviceFiles()}
	options := EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: files}
	err := Episodes(context.Background(), server.Client(), staging, root, []catalog.Episode{episode}, playlists, nil, resolver, options)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("Episodes() error = %v, want ENOSPC", err)
	}
	pending, err := (devicefs.Layout{Root: root}).LoadPendingManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("ENOSPC created pending ownership: %v", pending)
	}
	committed, err := (devicefs.Layout{Root: root}).LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(committed) != 0 {
		t.Fatalf("unpublished media acquired committed ownership: %v", committed)
	}
	if _, err := os.Stat(filepath.Join(root, "Podsync", "managed-files.txt")); !os.IsNotExist(err) {
		t.Fatalf("manifest committed despite ENOSPC, error %v", err)
	}
	if staged, err := os.ReadDir(staging); err != nil || len(staged) != 0 {
		t.Fatalf("failed sync left host staging files %v, error %v", staged, err)
	}

	managed, err := (devicefs.Layout{Root: root}).LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if err := Episodes(context.Background(), server.Client(), staging, root, []catalog.Episode{episode}, playlists, managed, resolver, EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()}); err != nil {
		t.Fatalf("retry after ENOSPC failed: %v", err)
	}
	if requests != 2 {
		t.Fatalf("download requests = %d, want retry to restage the episode", requests)
	}
	if pending, err := (devicefs.Layout{Root: root}).LoadPendingManagedPaths(); err != nil || len(pending) != 0 {
		t.Fatalf("pending ownership after retry = %v, error %v", pending, err)
	}
}

var errInjectedSignatureSave = errors.New("injected media signature save failure")

type failOnceMediaSignatureSave struct {
	DeviceFiles
	fail  bool
	calls int
}

type failMediaSignatureSaveFrom struct {
	DeviceFiles
	calls    int
	failFrom int
	fail     error
}

func (files *failMediaSignatureSaveFrom) SaveMediaSignatures(root string, signatures map[string]string) error {
	files.calls++
	if files.calls >= files.failFrom {
		return files.fail
	}
	return files.DeviceFiles.SaveMediaSignatures(root, signatures)
}

func (files *failOnceMediaSignatureSave) SaveMediaSignatures(root string, signatures map[string]string) error {
	files.calls++
	if files.fail {
		files.fail = false
		return errInjectedSignatureSave
	}
	return files.DeviceFiles.SaveMediaSignatures(root, signatures)
}

type noSpaceFilePlan struct {
	DeviceFiles
}

func (*noSpaceFilePlan) ApplyFilePlan(context.Context, string, FilePlan, FileProgressFunc) error {
	return syscall.ENOSPC
}
