package mediaops

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/download"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestExtractVideoAudioCopiesRockboxCompatibleAAC(t *testing.T) {
	argsPath := installFakeMediaTools(t, "aac", `
printf '%s\n' "$@" > "$PODSYNC_TEST_FFMPEG_ARGS"
for output do :; done
printf extracted > "$output"
`)
	input := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(input, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	output, extension, err := extractVideoAudio(context.Background(), input, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if extension != ".m4a" || filepath.Ext(output) != extension {
		t.Fatalf("output = %q, extension = %q; want m4a", output, extension)
	}
	if data, err := os.ReadFile(output); err != nil || string(data) != "extracted" {
		t.Fatalf("extracted output = %q, error %v", data, err)
	}
	args, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "-c:a\ncopy\n") || !strings.Contains(string(args), "-f\nipod\n") {
		t.Fatalf("AAC was not stream-copied to an iPod-compatible MP4 container: %q", args)
	}
}

func TestExtractVideoAudioReportsActualProbeAndConversionStages(t *testing.T) {
	installFakeMediaTools(t, "aac", "for output do :; done\nprintf extracted > \"$output\"\n")
	input := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(input, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	var events []deviceport.MediaProcessingEvent
	if _, _, err := extractVideoAudioWithProgress(context.Background(), input, t.TempDir(), func(event deviceport.MediaProcessingEvent) {
		events = append(events, event)
	}); err != nil {
		t.Fatal(err)
	}
	want := []struct {
		stage deviceport.MediaProcessingStage
		name  string
	}{
		{deviceport.MediaProcessingStarted, "FFprobe audio validation"},
		{deviceport.MediaProcessingCompleted, "FFprobe audio validation"},
		{deviceport.MediaProcessingStarted, "FFmpeg stream copy"},
		{deviceport.MediaProcessingCompleted, "FFmpeg stream copy"},
	}
	if len(events) != len(want) {
		t.Fatalf("media processing progress = %+v, want %d operation boundaries", events, len(want))
	}
	for index, expected := range want {
		if events[index].Stage != expected.stage || events[index].Name != expected.name {
			t.Errorf("processing event %d = %+v, want stage %d for %q", index, events[index], expected.stage, expected.name)
		}
	}
}

func TestExtractVideoAudioProducesAACOnlyFileWithRealFFmpeg(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe is not installed")
	}
	directory := t.TempDir()
	input := filepath.Join(directory, "video.mp4")
	generate := exec.Command(ffmpeg,
		"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=c=black:s=32x32:r=2:d=1",
		"-f", "lavfi", "-i", "sine=frequency=1000:duration=1",
		"-c:v", "mpeg4", "-c:a", "aac", "-shortest", "-movflags", "+faststart",
		input,
	)
	if output, err := generate.CombinedOutput(); err != nil {
		t.Fatalf("generate synthetic MP4: %v: %s", err, output)
	}

	output, extension, err := extractVideoAudio(context.Background(), input, directory)
	if err != nil {
		t.Fatal(err)
	}
	if extension != ".m4a" {
		t.Fatalf("AAC output extension = %q, want .m4a", extension)
	}
	probe := exec.Command(ffprobe, "-v", "error", "-protocol_whitelist", "file,pipe", "-select_streams", "a:0", "-show_entries", "stream=codec_name", "-of", "default=noprint_wrappers=1:nokey=1", output)
	if data, err := probe.Output(); err != nil || strings.TrimSpace(string(data)) != "aac" {
		t.Fatalf("output audio codec = %q, error %v; want aac", data, err)
	}
	videoProbe := exec.Command(ffprobe, "-v", "error", "-protocol_whitelist", "file,pipe", "-select_streams", "v:0", "-show_entries", "stream=codec_name", "-of", "default=noprint_wrappers=1:nokey=1", output)
	if data, err := videoProbe.Output(); err != nil || strings.TrimSpace(string(data)) != "" {
		t.Fatalf("extracted output contains video stream %q, error %v", data, err)
	}
}

func TestExtractVideoAudioFallsBackToMP3ForUnsupportedCodec(t *testing.T) {
	argsPath := installFakeMediaTools(t, "eac3", `
printf '%s\n' "$@" > "$PODSYNC_TEST_FFMPEG_ARGS"
for output do :; done
printf extracted > "$output"
`)
	input := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(input, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	output, extension, err := extractVideoAudio(context.Background(), input, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if extension != ".mp3" || filepath.Ext(output) != extension {
		t.Fatalf("output = %q, extension = %q; want mp3", output, extension)
	}
	args, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "-c:a\nlibmp3lame\n") {
		t.Fatalf("unsupported audio codec was not encoded to MP3: %q", args)
	}
}

func TestExtractVideoAudioFallsBackWhenStreamCopyFails(t *testing.T) {
	toolDirectory := t.TempDir()
	argsPath := filepath.Join(toolDirectory, "ffmpeg-args")
	callsPath := filepath.Join(toolDirectory, "ffmpeg-calls")
	t.Setenv("PODSYNC_TEST_FFMPEG_ARGS", argsPath)
	t.Setenv("PODSYNC_TEST_FFMPEG_CALLS", callsPath)
	writeFakeTool(t, filepath.Join(toolDirectory, "ffprobe"), "printf 'aac\\n'\n")
	writeFakeTool(t, filepath.Join(toolDirectory, "ffmpeg"), `
count=0
if [ -f "$PODSYNC_TEST_FFMPEG_CALLS" ]; then read count < "$PODSYNC_TEST_FFMPEG_CALLS"; fi
count=$((count + 1))
printf '%s' "$count" > "$PODSYNC_TEST_FFMPEG_CALLS"
printf '%s\n' "$@" > "$PODSYNC_TEST_FFMPEG_ARGS"
if [ "$count" -eq 1 ]; then exit 1; fi
for output do :; done
printf extracted > "$output"
`)
	t.Setenv("PATH", toolDirectory)
	input := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(input, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	output, extension, err := extractVideoAudio(context.Background(), input, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if extension != ".mp3" {
		t.Fatalf("fallback extension = %q, want .mp3", extension)
	}
	if calls, err := os.ReadFile(callsPath); err != nil || string(calls) != "2" {
		t.Fatalf("ffmpeg calls = %q, error %v; want stream-copy attempt and MP3 fallback", calls, err)
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatalf("MP3 fallback output missing: %v", err)
	}
}

func TestExtractVideoAudioRejectsVideosWithoutAudio(t *testing.T) {
	installFakeMediaTools(t, "", "for output do :; done\nprintf extracted > \"$output\"\n")
	input := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(input, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := extractVideoAudio(context.Background(), input, t.TempDir()); err == nil || !strings.Contains(err.Error(), "no audio stream") {
		t.Fatalf("extractVideoAudio() error = %v, want no-audio error", err)
	}
}

func TestExtractVideoAudioHonorsCancellationDuringProbe(t *testing.T) {
	directory := t.TempDir()
	readyPath := filepath.Join(directory, "ffprobe-ready")
	pidPath := filepath.Join(directory, "ffprobe-pid")
	writeFakeTool(t, filepath.Join(directory, "ffprobe"), "printf '%s\\n' \"$$\" > \"$PODSYNC_TEST_FFPROBE_PID\"\n: > \"$PODSYNC_TEST_FFPROBE_READY\"\nexec /bin/sleep 10\n")
	writeFakeTool(t, filepath.Join(directory, "ffmpeg"), "exit 1\n")
	t.Setenv("PODSYNC_TEST_FFPROBE_READY", readyPath)
	t.Setenv("PODSYNC_TEST_FFPROBE_PID", pidPath)
	t.Setenv("PATH", directory)
	input := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(input, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, err := extractVideoAudio(ctx, input, t.TempDir())
		result <- err
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("extractVideoAudio() did not clean up after cancellation")
		}
	}()

	deadline := time.NewTimer(5 * time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("ffprobe did not signal readiness")
		case <-ticker.C:
		}
	}
	pidBytes, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil {
		t.Fatalf("parse ffprobe PID: %v", err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("extractVideoAudio() error = %v, want cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("extractVideoAudio() did not return after cancellation")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("ffprobe process %d remains after cancellation (kill error: %v)", pid, err)
	}
}

func TestDownloadEpisodeExtractsVideoOnlyWhenEnabled(t *testing.T) {
	toolDirectory := t.TempDir()
	installFakeMediaToolsInDirectory(t, toolDirectory, "aac", "for output do :; done\nprintf extracted > \"$output\"\n")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video"))
	}))
	defer server.Close()
	staging := t.TempDir()
	episode := catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}

	result, unsupported, err := NewWithVideoAudioExtraction(1024, true).DownloadEpisode(context.Background(), server.Client(), episode, staging)
	if err != nil || unsupported || result.Extension != ".m4a" {
		t.Fatalf("extraction result = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
	if _, err := os.Stat(result.Path); err != nil {
		t.Fatalf("extracted audio is missing: %v", err)
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || filepath.Ext(entries[0].Name()) != ".m4a" {
		t.Fatalf("staging entries = %v, want only extracted m4a", entries)
	}

	result, unsupported, err = NewWithVideoAudioExtraction(1024, false).DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if result.Path != "" || !unsupported || !errors.Is(err, download.ErrUnsupportedMedia) {
		t.Fatalf("extraction-disabled result = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
}

func TestVideoCacheStoresOriginalOnlyAfterSuccessfulExtraction(t *testing.T) {
	toolDirectory := t.TempDir()
	installFakeMediaToolsInDirectory(t, toolDirectory, "aac", "for output do :; done\nprintf extracted > \"$output\"\n")
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("original video"))
	}))
	defer server.Close()

	episode := catalog.Episode{Title: "Video episode", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg", Length: 14}}
	cacheDirectory := t.TempDir()
	operations := NewWithHostCache(1024, true, cacheDirectory, 1024, nil)
	first, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if err != nil || unsupported || first.Extension != ".m4a" {
		t.Fatalf("first extraction = %+v, unsupported=%v, error=%v", first, unsupported, err)
	}
	entries, err := os.ReadDir(cacheDirectory)
	if err != nil {
		t.Fatal(err)
	}
	var cachedOriginal bool
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".media" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(cacheDirectory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		cachedOriginal = string(data) == "original video"
	}
	if !cachedOriginal {
		t.Fatal("cache did not preserve the original video response")
	}
	second, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if err != nil || unsupported || second.Extension != ".m4a" {
		t.Fatalf("cached extraction = %+v, unsupported=%v, error=%v", second, unsupported, err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("video requests = %d, want one", got)
	}
}

func TestVideoThatCannotBeExtractedIsNotCached(t *testing.T) {
	toolDirectory := t.TempDir()
	writeFakeTool(t, filepath.Join(toolDirectory, "ffprobe"), "printf 'aac\\n'\n")
	t.Setenv("PATH", toolDirectory)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video"))
	}))
	defer server.Close()

	cacheDirectory := t.TempDir()
	episode := catalog.Episode{Title: "Unextractable", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg", Length: 5}}
	result, unsupported, err := NewWithHostCache(1024, true, cacheDirectory, 1024, nil).DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if result.Path != "" || !unsupported || !errors.Is(err, download.ErrUnsupportedMedia) {
		t.Fatalf("failed extraction = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
	entries, err := os.ReadDir(cacheDirectory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".media" || filepath.Ext(entry.Name()) == ".json" {
			t.Fatalf("unusable video was cached: %v", entries)
		}
	}
}

func TestCachedVideoDoesNotBypassExtractionOptIn(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video"))
	}))
	defer server.Close()

	episode := catalog.Episode{Title: "Video", Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg", Length: 5}}
	cacheDirectory := t.TempDir()
	operations := NewWithHostCache(1024, false, cacheDirectory, 1024, nil)
	original := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(original, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stored, err := operations.cache.Store(context.Background(), episode, original, true); err != nil || !stored {
		t.Fatalf("Store(video candidate) = %v, %v; want stored", stored, err)
	}

	result, unsupported, err := operations.DownloadEpisode(context.Background(), server.Client(), episode, t.TempDir())
	if result.Path != "" || !unsupported || !errors.Is(err, download.ErrUnsupportedMedia) {
		t.Fatalf("video without extraction = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
	if requests.Load() != 1 {
		t.Fatalf("network requests = %d, want one fresh request when extraction is disabled", requests.Load())
	}
}

func TestDownloadEpisodeTreatsMissingFFmpegAsSkippableWhenExtractionEnabled(t *testing.T) {
	toolDirectory := t.TempDir()
	writeFakeTool(t, filepath.Join(toolDirectory, "ffprobe"), "printf 'aac\\n'\n")
	t.Setenv("PATH", toolDirectory)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video"))
	}))
	defer server.Close()
	staging := t.TempDir()
	episode := catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}

	result, unsupported, err := NewWithVideoAudioExtraction(1024, true).DownloadEpisode(context.Background(), server.Client(), episode, staging)
	if result.Path != "" || !unsupported || !errors.Is(err, download.ErrUnsupportedMedia) {
		t.Fatalf("missing-ffmpeg result = %+v, unsupported=%v, error=%v", result, unsupported, err)
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staged video was not cleaned after missing-ffmpeg skip: %v", entries)
	}
}

func installFakeMediaTools(t *testing.T, codec, ffmpegScript string) string {
	t.Helper()
	directory := t.TempDir()
	installFakeMediaToolsInDirectory(t, directory, codec, ffmpegScript)
	t.Setenv("PATH", directory)
	return filepath.Join(directory, "ffmpeg-args")
}

func installFakeMediaToolsInDirectory(t *testing.T, directory, codec, ffmpegScript string) {
	t.Helper()
	t.Setenv("PODSYNC_TEST_FFMPEG_ARGS", filepath.Join(directory, "ffmpeg-args"))
	writeFakeTool(t, filepath.Join(directory, "ffprobe"), "printf '%s\\n' \""+codec+"\"\n")
	writeFakeTool(t, filepath.Join(directory, "ffmpeg"), ffmpegScript)
	t.Setenv("PATH", directory)
}

func writeFakeTool(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}
