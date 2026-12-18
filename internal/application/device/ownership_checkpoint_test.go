package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestOwnershipCheckpointPersistsSignatureBeforeManifest(t *testing.T) {
	server := checkpointServer()
	defer server.Close()
	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	episode := checkpointEpisode(server.URL, 1)
	relative := resolver.RelativePathFor(episode)
	files := &checkpointTestFiles{DeviceFiles: realDeviceFiles(), requireSignatureBeforeManifest: relative}

	if err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{episode}, nil, nil, resolver, EpisodeSyncOptions{
		MediaOps: realMediaOperations(),
		Files:    files,
	}); err != nil {
		t.Fatalf("Episodes() error = %v", err)
	}
	if len(files.events) < 2 || files.events[0] != "signatures" || files.events[1] != "manifest" {
		t.Fatalf("checkpoint persistence order = %v, want signatures then manifest", files.events)
	}
}

func TestSignatureCheckpointFailureStopsBeforeLaterGroupsAndFinalization(t *testing.T) {
	server := checkpointServer()
	defer server.Close()
	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	episodes := make([]catalog.Episode, mediaOwnershipCheckpointSize+1)
	for i := range episodes {
		episodes[i] = checkpointEpisode(server.URL, i)
	}
	playlistPath := "Playlists/episodes.m3u8"
	files := &checkpointTestFiles{DeviceFiles: realDeviceFiles(), failSignatureBeforeWrite: errInjectedCheckpointSignature}
	playlists := []PlaylistFile{
		{Relative: playlistPath, Content: []byte("#EXTM3U\n")},
		{Relative: "Podsync/managed-files.txt", Content: []byte("manifest placeholder\n")},
	}
	err := Episodes(context.Background(), server.Client(), t.TempDir(), root, episodes, playlists, nil, resolver, EpisodeSyncOptions{
		MediaOps: realMediaOperations(),
		Files:    files,
	})
	if !errors.Is(err, errInjectedCheckpointSignature) {
		t.Fatalf("Episodes() error = %v, want injected signature checkpoint error", err)
	}
	if files.copyApplyCalls != 1 || files.finalApplyCalls != 0 {
		t.Fatalf("copy/final ApplyFilePlan calls = %d/%d, want 1/0", files.copyApplyCalls, files.finalApplyCalls)
	}
	if len(files.events) != 1 || files.events[0] != "signatures" {
		t.Fatalf("persistence calls after signature failure = %v, want signature attempt only", files.events)
	}
	committed, loadErr := (devicefs.Layout{Root: root}).LoadCommittedManagedPaths()
	if loadErr != nil || len(committed) != 0 {
		t.Fatalf("committed paths after signature failure = %v, error %v", committed, loadErr)
	}
	if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(playlistPath))); !os.IsNotExist(statErr) {
		t.Fatalf("playlist finalized after signature failure; stat error = %v", statErr)
	}
	lastPath := resolver.RelativePathFor(episodes[len(episodes)-1])
	if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(lastPath))); !os.IsNotExist(statErr) {
		t.Fatalf("later checkpoint group was copied after signature failure; stat error = %v", statErr)
	}
}

func TestSignatureSaveUncertainOutcomeDoesNotGrantOwnership(t *testing.T) {
	server := checkpointServer()
	defer server.Close()
	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	episode := checkpointEpisode(server.URL, 1)
	relative := resolver.RelativePathFor(episode)
	files := &checkpointTestFiles{DeviceFiles: realDeviceFiles(), signatureAfterWriteError: errInjectedCheckpointSignature}
	err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{episode}, nil, nil, resolver, EpisodeSyncOptions{
		MediaOps: realMediaOperations(),
		Files:    files,
	})
	if !errors.Is(err, errInjectedCheckpointSignature) {
		t.Fatalf("first sync error = %v, want uncertain signature-write error", err)
	}
	layout := devicefs.Layout{Root: root}
	signatures, err := layout.LoadMediaSignatures()
	if err != nil || signatures[relative] != mediaSignature(episode) {
		t.Fatalf("signature after write-then-error = %v, error %v", signatures, err)
	}
	committed, err := layout.LoadCommittedManagedPaths()
	if err != nil || containsPath(committed, relative) {
		t.Fatalf("write-then-error signature authorized committed path %v, error %v", committed, err)
	}
	assertRetryRefusesUncommittedMedia(t, server, root, resolver, episode, relative, 1)
}

func TestManifestSaveUncertainOutcomeUsesActualDurableState(t *testing.T) {
	server := checkpointServer()
	defer server.Close()
	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	episode := checkpointEpisode(server.URL, 1)
	relative := resolver.RelativePathFor(episode)
	files := &checkpointTestFiles{DeviceFiles: realDeviceFiles(), manifestAfterWriteError: errInjectedCheckpointManifest}
	err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{episode}, nil, nil, resolver, EpisodeSyncOptions{
		MediaOps: realMediaOperations(),
		Files:    files,
	})
	if !errors.Is(err, errInjectedCheckpointManifest) {
		t.Fatalf("first sync error = %v, want uncertain manifest-write error", err)
	}
	layout := devicefs.Layout{Root: root}
	committed, err := layout.LoadCommittedManagedPaths()
	if err != nil || !containsPath(committed, relative) {
		t.Fatalf("write-then-error durable manifest = %v, error %v", committed, err)
	}
	signatures, err := layout.LoadMediaSignatures()
	if err != nil || signatures[relative] != mediaSignature(episode) {
		t.Fatalf("signature before manifest = %v, error %v", signatures, err)
	}
	if err := Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{episode}, nil, committed, resolver, EpisodeSyncOptions{
		MediaOps: realMediaOperations(),
		Files:    realDeviceFiles(),
	}); err != nil {
		t.Fatalf("retry using durable committed manifest failed: %v", err)
	}
	if got := serverRequests.Load(); got != 1 {
		t.Fatalf("download requests after durable manifest write = %d, want 1", got)
	}
}

func TestCopyAndCheckpointFailuresBothRemainInspectable(t *testing.T) {
	server := checkpointServer()
	defer server.Close()
	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	episodes := []catalog.Episode{checkpointEpisode(server.URL, 1), checkpointEpisode(server.URL, 2)}
	files := &checkpointTestFiles{
		DeviceFiles:              realDeviceFiles(),
		failSignatureBeforeWrite: errInjectedCheckpointSignature,
		corruptSecondCopySource:  true,
	}
	err := Episodes(context.Background(), server.Client(), t.TempDir(), root, episodes, nil, nil, resolver, EpisodeSyncOptions{
		MediaOps: realMediaOperations(),
		Files:    files,
	})
	if !errors.Is(err, errInjectedCheckpointSignature) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("combined copy/checkpoint error = %v; want both signature error and source-not-exist error", err)
	}
	if !strings.Contains(err.Error(), "copy group failed") || !strings.Contains(err.Error(), "checkpoint") {
		t.Fatalf("combined error lacks both contexts: %v", err)
	}
	if files.copyApplyCalls != 1 || files.finalApplyCalls != 0 {
		t.Fatalf("copy/final ApplyFilePlan calls = %d/%d, want 1/0", files.copyApplyCalls, files.finalApplyCalls)
	}
}

func TestCopyFailureCheckpointsEarlierPublishedFilesBeforeReturning(t *testing.T) {
	server := checkpointServer()
	defer server.Close()
	root := t.TempDir()
	resolver := media.Resolver{1: "feed-1"}
	episodes := []catalog.Episode{checkpointEpisode(server.URL, 1), checkpointEpisode(server.URL, 2)}
	files := &checkpointTestFiles{DeviceFiles: realDeviceFiles(), corruptSecondCopySource: true}
	err := Episodes(context.Background(), server.Client(), t.TempDir(), root, episodes, nil, nil, resolver, EpisodeSyncOptions{
		MediaOps: realMediaOperations(),
		Files:    files,
	})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copy error = %v, want the injected missing copy source", err)
	}
	firstPath := resolver.RelativePathFor(episodes[0])
	secondPath := resolver.RelativePathFor(episodes[1])
	committed, err := (devicefs.Layout{Root: root}).LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	if !containsPath(committed, firstPath) || containsPath(committed, secondPath) {
		t.Fatalf("committed paths after partial copy failure = %v, want only %q", committed, firstPath)
	}
	if len(files.events) < 2 || files.events[0] != "signatures" || files.events[1] != "manifest" {
		t.Fatalf("partial-copy checkpoint order = %v, want signatures then manifest", files.events)
	}
	if files.finalApplyCalls != 0 {
		t.Fatalf("finalization ran after copy failure: %d final ApplyFilePlan calls", files.finalApplyCalls)
	}
	if content, readErr := os.ReadFile(filepath.Join(root, filepath.FromSlash(firstPath))); readErr != nil || string(content) != "checkpoint media" {
		t.Fatalf("confirmed first publication = %q, read error %v", content, readErr)
	}
	if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(secondPath))); !os.IsNotExist(statErr) {
		t.Fatalf("failed second copy left a destination, stat error %v", statErr)
	}
}

var (
	errInjectedCheckpointSignature = errors.New("injected signature checkpoint failure")
	errInjectedCheckpointManifest  = errors.New("injected committed-manifest checkpoint failure")
	serverRequests                 atomic.Int32
)

func checkpointServer() *httptest.Server {
	serverRequests.Store(0)
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		serverRequests.Add(1)
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("checkpoint media"))
	}))
}

func checkpointEpisode(serverURL string, id int) catalog.Episode {
	return catalog.Episode{
		FeedID: 1,
		GUID:   fmt.Sprintf("checkpoint-test-%d", id),
		Title:  fmt.Sprintf("Checkpoint episode %d", id),
		Enclosure: catalog.Enclosure{
			URL:  serverURL,
			Type: "audio/ogg",
		},
	}
}

func assertRetryRefusesUncommittedMedia(t *testing.T, server *httptest.Server, root string, resolver media.Resolver, episode catalog.Episode, relative string, requests int32) {
	t.Helper()
	managed, err := (devicefs.Layout{Root: root}).LoadManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	err = Episodes(context.Background(), server.Client(), t.TempDir(), root, []catalog.Episode{episode}, nil, managed, resolver, EpisodeSyncOptions{
		MediaOps: realMediaOperations(),
		Files:    realDeviceFiles(),
	})
	var collision *deviceport.UnmanagedMediaDestinationError
	if !errors.As(err, &collision) || collision.Relative != relative {
		t.Fatalf("retry error = %v, want unmanaged collision at %q", err, relative)
	}
	if got := serverRequests.Load(); got != requests {
		t.Fatalf("download requests after collision = %d, want %d", got, requests)
	}
}

type checkpointTestFiles struct {
	DeviceFiles
	events                         []string
	requireSignatureBeforeManifest string
	failSignatureBeforeWrite       error
	signatureAfterWriteError       error
	manifestAfterWriteError        error
	corruptSecondCopySource        bool
	copyApplyCalls                 int
	finalApplyCalls                int
}

func (files *checkpointTestFiles) SaveMediaSignatures(root string, signatures map[string]string) error {
	files.events = append(files.events, "signatures")
	if files.failSignatureBeforeWrite != nil {
		err := files.failSignatureBeforeWrite
		files.failSignatureBeforeWrite = nil
		return err
	}
	if err := files.DeviceFiles.SaveMediaSignatures(root, signatures); err != nil {
		return err
	}
	if files.signatureAfterWriteError != nil {
		err := files.signatureAfterWriteError
		files.signatureAfterWriteError = nil
		return err
	}
	return nil
}

func (files *checkpointTestFiles) SaveCommittedManagedPaths(root string, paths []string) error {
	files.events = append(files.events, "manifest")
	if files.requireSignatureBeforeManifest != "" {
		signatures, err := files.DeviceFiles.LoadMediaSignatures(root)
		if err != nil {
			return err
		}
		if signatures[files.requireSignatureBeforeManifest] == "" {
			return errors.New("manifest checkpoint ran before matching signature was durable")
		}
	}
	if err := files.DeviceFiles.SaveCommittedManagedPaths(root, paths); err != nil {
		return err
	}
	if files.manifestAfterWriteError != nil {
		err := files.manifestAfterWriteError
		files.manifestAfterWriteError = nil
		return err
	}
	return nil
}

func (files *checkpointTestFiles) ApplyFilePlan(ctx context.Context, root string, plan FilePlan, progress FileProgressFunc) error {
	if len(plan.Copies) > 0 {
		files.copyApplyCalls++
		if files.corruptSecondCopySource && len(plan.Copies) > 1 {
			plan.Copies[1].Source = filepath.Join(tNoSuchDirectory, "missing-source")
		}
	} else if len(plan.Playlists) > 0 || len(plan.Deletes) > 0 {
		files.finalApplyCalls++
	}
	return files.DeviceFiles.ApplyFilePlan(ctx, root, plan, progress)
}

const tNoSuchDirectory = "/podsync-checkpoint-test-source-does-not-exist"
