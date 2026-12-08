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
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestEpisodesRetryAfterManifestCommitButSignatureSaveFailure(t *testing.T) {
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
	managed, err := layout.LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(managed) != 2 || !containsPath(managed, relative) || !containsPath(managed, playlistPath) {
		t.Fatalf("manifest after signature failure = %v, want committed media and playlist", managed)
	}
	if pending, err := layout.LoadPendingManagedPaths(); err != nil || len(pending) != 0 {
		t.Fatalf("pending ownership after manifest commit = %v, error %v", pending, err)
	}
	installed := filepath.Join(root, filepath.FromSlash(relative))
	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("installed media missing after signature failure: %v", err)
	}

	if err := Episodes(
		context.Background(), server.Client(), t.TempDir(), root,
		[]catalog.Episode{episode}, playlists, managed, resolver,
		EpisodeSyncOptions{MediaOps: realMediaOperations(), Files: realDeviceFiles()},
	); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if requests != 1 {
		t.Fatalf("retry downloaded media again; requests=%d, want 1", requests)
	}
	signatures, err := layout.LoadMediaSignatures()
	if err != nil {
		t.Fatal(err)
	}
	if signatures[relative] != mediaSignature(episode) {
		t.Fatalf("retry did not restore media signature: %v", signatures)
	}
}

func TestEpisodesRetainsPendingOwnershipAfterDeviceRunsOutOfSpace(t *testing.T) {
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
	if !containsPath(pending, relative) || !containsPath(pending, playlistPath) {
		t.Fatalf("pending ownership after ENOSPC = %v", pending)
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
	fail bool
}

func (files *failOnceMediaSignatureSave) SaveMediaSignatures(root string, signatures map[string]string) error {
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
