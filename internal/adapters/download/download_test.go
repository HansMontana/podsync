package download

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestEpisodeDownloadsToStaging(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("audio data"))
	}))
	defer server.Close()

	staging := filepath.Join(t.TempDir(), "staging")
	path, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}, staging)
	if err != nil {
		t.Fatalf("Episode() returned error: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() returned error: %v", err)
	}
	if string(data) != "audio data" {
		t.Fatalf("got %q", data)
	}
	if filepath.Dir(path) != staging {
		t.Fatalf("download escaped staging directory: %q", path)
	}
}

func TestEpisodeReportsMeasuredBytesWithKnownAndUnknownTotals(t *testing.T) {
	payload := bytes.Repeat([]byte{0xa5}, 1<<20)
	for _, knownTotal := range []bool{true, false} {
		name := "unknown total"
		if knownTotal {
			name = "known total"
		}
		t.Run(name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "audio/mpeg")
				if knownTotal {
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				} else {
					w.(http.Flusher).Flush()
				}
				for offset := 0; offset < len(payload); offset += 64 << 10 {
					end := min(offset+(64<<10), len(payload))
					if _, err := w.Write(payload[offset:end]); err != nil {
						return
					}
					if !knownTotal {
						w.(http.Flusher).Flush()
					}
				}
			}))
			defer server.Close()

			var updates []Progress
			path, _, err := EpisodeWithVideoCandidateProgress(
				context.Background(), server.Client(),
				catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}},
				t.TempDir(), DefaultMaxEpisodeDownloadSize, false,
				func(update Progress) { updates = append(updates, update) },
			)
			if err != nil {
				t.Fatalf("EpisodeWithVideoCandidateProgress() error: %v", err)
			}
			if len(updates) < 2 {
				t.Fatalf("progress updates = %+v, want start and measured completion", updates)
			}
			for index := 1; index < len(updates); index++ {
				if updates[index].Bytes < updates[index-1].Bytes {
					t.Fatalf("download byte progress moved backwards: %+v", updates)
				}
			}
			last := updates[len(updates)-1]
			if last.Bytes != int64(len(payload)) {
				t.Fatalf("measured bytes = %d, want %d", last.Bytes, len(payload))
			}
			prefixReports := 0
			for _, update := range updates {
				if update.Bytes == 512 {
					prefixReports++
				}
			}
			if prefixReports != 1 {
				t.Fatalf("already-read prefix was reported %d times in %+v, want once", prefixReports, updates)
			}
			if knownTotal && last.TotalBytes != int64(len(payload)) {
				t.Fatalf("known total = %d, want %d", last.TotalBytes, len(payload))
			}
			if !knownTotal && last.TotalBytes != 0 {
				t.Fatalf("unknown total was reported as %d bytes", last.TotalBytes)
			}
			info, err := os.Stat(path)
			if err != nil || info.Size() != int64(len(payload)) {
				t.Fatalf("staged file size = %v, error %v; want %d bytes", info, err, len(payload))
			}
		})
	}
}

func TestEpisodeRejectsFailedResponse(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()

	if _, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL}}, t.TempDir()); err == nil {
		t.Fatal("Episode() accepted a failed response")
	}
}

func TestEpisodeRejectsUnrequestedPartialResponse(t *testing.T) {
	var reached atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
		if r.Header.Get("Range") != "" {
			t.Errorf("unexpected Range request: %q", r.Header.Get("Range"))
		}
		w.Header().Set("Content-Type", "audio/ogg")
		w.Header().Set("Content-Range", "bytes 0-4/100")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()
	staging := t.TempDir()

	_, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg"}}, staging)
	if err == nil || !strings.Contains(err.Error(), "206 Partial Content") {
		t.Fatalf("Episode() error = %v, want rejection of HTTP 206", err)
	}
	if !reached.Load() {
		t.Fatal("partial-response handler was not reached")
	}
	assertStagingDirectoryEmpty(t, staging)
}

func TestEpisodeRejectsNonAudioResponse(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video"))
	}))
	defer server.Close()

	_, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}, t.TempDir())
	if !errors.Is(err, ErrUnsupportedMedia) {
		t.Fatalf("Episode() error = %v, want unsupported media", err)
	}
}

func TestEpisodeReturnsDeclaredVideoAsExtractionCandidateOnlyWhenEnabled(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video"))
	}))
	defer server.Close()
	episodeValue := catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}

	path, candidate, err := EpisodeWithVideoCandidate(context.Background(), server.Client(), episodeValue, t.TempDir(), 1024, true)
	if err != nil || !candidate {
		t.Fatalf("EpisodeWithVideoCandidate() = %q, %v, %v; want staged video candidate", path, candidate, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if path, candidate, err := EpisodeWithVideoCandidate(context.Background(), server.Client(), episodeValue, t.TempDir(), 1024, false); path != "" || candidate || !errors.Is(err, ErrUnsupportedMedia) {
		t.Fatalf("disabled candidate result = %q, %v, %v; want unsupported media", path, candidate, err)
	}

	episodeValue.Enclosure.Type = "video/mp4"
	if path, candidate, err := EpisodeWithVideoCandidate(context.Background(), server.Client(), episodeValue, t.TempDir(), 1024, true); path != "" || candidate || !errors.Is(err, ErrUnsupportedMedia) {
		t.Fatalf("video-declared RSS result = %q, %v, %v; want unsupported media", path, candidate, err)
	}
}

func TestEpisodeRejectsHTMLResponseDeclaredAsAudio(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>not audio</body></html>"))
	}))
	defer server.Close()

	_, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}, t.TempDir())
	if !errors.Is(err, ErrUnsupportedMedia) {
		t.Fatalf("Episode() error = %v, want unsupported media", err)
	}
}

func TestEpisodeRejectsVideoSignatureWithoutContentType(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'})
	}))
	defer server.Close()

	_, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}, t.TempDir())
	if !errors.Is(err, ErrUnsupportedMedia) {
		t.Fatalf("Episode() error = %v, want unsupported media", err)
	}
}

func TestEpisodeAllowsEnclosureLengthAboveHistoricalLimit(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	path, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg", Length: 1<<30 + 1}}, t.TempDir())
	if err != nil {
		t.Fatalf("Episode() rejected large advisory response length: %v", err)
	}
	if data, readErr := os.ReadFile(path); readErr != nil || string(data) != "audio" {
		t.Fatalf("got data %q, error %v", data, readErr)
	}
}

func TestEpisodeRejectsMissingAudioURL(t *testing.T) {
	if _, err := Episode(context.Background(), nil, catalog.Episode{}, t.TempDir()); err == nil {
		t.Fatal("Episode() accepted an episode without an audio URL")
	}
}

func TestEpisodeRejectsEmptyDownload(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	if _, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL}}, t.TempDir()); err == nil {
		t.Fatal("Episode() accepted an empty download")
	}
}

func TestEpisodeAllowsAdvisoryEnclosureSizeMismatch(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()
	path, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg", Length: 6}}, t.TempDir())
	if err != nil {
		t.Fatalf("Episode() rejected an advisory size mismatch: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "audio" {
		t.Fatalf("got %q", data)
	}
}

func TestEpisodeAllowsLegitimateShortKnownAndUnknownResponses(t *testing.T) {
	payload := []byte("short audio")
	for _, knownLength := range []bool{true, false} {
		name := "unknown HTTP length"
		if knownLength {
			name = "known HTTP length"
		}
		t.Run(name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "audio/ogg")
				if knownLength {
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				} else {
					w.(http.Flusher).Flush()
				}
				_, _ = w.Write(payload)
			}))
			defer server.Close()

			path, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{
				URL: server.URL, Type: "audio/ogg", Length: int64(len(payload) + 100),
			}}, t.TempDir())
			if err != nil {
				t.Fatalf("Episode() rejected a legitimate short response: %v", err)
			}
			if data, readErr := os.ReadFile(path); readErr != nil || !bytes.Equal(data, payload) {
				t.Fatalf("staged response = %q, error = %v; want %q", data, readErr, payload)
			}
		})
	}
}

func TestEpisodeRejectsResponseAboveMaximumSize(t *testing.T) {
	if DefaultMaxEpisodeDownloadSize != 3<<30 {
		t.Fatalf("default episode download limit = %d, want %d", DefaultMaxEpisodeDownloadSize, int64(3<<30))
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Content-Length", strconv.FormatInt(DefaultMaxEpisodeDownloadSize+1, 10))
		_, _ = w.Write([]byte("audio"))
	}))
	defer server.Close()

	_, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}, t.TempDir())
	if !errors.Is(err, ErrDownloadTooLarge) {
		t.Fatalf("Episode() error = %v, want size error", err)
	}
}

func TestEpisodeRejectsChunkedResponseAboveMaximumSize(t *testing.T) {
	const testLimit int64 = 2 << 20
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		for written := int64(0); written <= testLimit; written += 1 << 20 {
			chunk := make([]byte, 1<<20)
			if remaining := testLimit + 1 - written; remaining < int64(len(chunk)) {
				chunk = chunk[:remaining]
			}
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	staging := t.TempDir()
	_, err := episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/mpeg"}}, staging, testLimit)
	if !errors.Is(err, ErrDownloadTooLarge) {
		t.Fatalf("Episode() error = %v, want size error", err)
	}
	assertStagingDirectoryEmpty(t, staging)
}

func TestEpisodeRemovesTemporaryFileAfterResponseReadFailure(t *testing.T) {
	staging := t.TempDir()
	client := clientWithTestResponseBody(&testResponseBody{
		data: bytes.Repeat([]byte{'a'}, 512),
		err:  errors.New("injected response read failure"),
	})
	_, err := EpisodeWithLimit(
		context.Background(), client,
		catalog.Episode{Enclosure: catalog.Enclosure{URL: "https://example.com/episode", Type: "audio/ogg"}},
		staging, 1024,
	)
	if err == nil {
		t.Fatal("EpisodeWithLimit() accepted a response body read failure")
	}
	assertStagingDirectoryEmpty(t, staging)
}

func TestEpisodeRejectsResponseShorterThanDeclaredHTTPLength(t *testing.T) {
	for _, test := range []struct {
		name        string
		bodySize    int
		contentSize int
	}{
		{name: "within inspection buffer", bodySize: 11, contentSize: 100},
		{name: "after inspection buffer", bodySize: 700, contentSize: 1000},
	} {
		t.Run(test.name, func(t *testing.T) {
			var reached atomic.Bool
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reached.Store(true)
				w.Header().Set("Content-Type", "audio/ogg")
				w.Header().Set("Content-Length", strconv.Itoa(test.contentSize))
				_, _ = w.Write(bytes.Repeat([]byte{'a'}, test.bodySize))
			}))
			defer server.Close()
			staging := t.TempDir()

			_, err := EpisodeWithLimit(
				context.Background(), server.Client(),
				catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg", Length: 1}},
				staging, 2048,
			)
			if !reached.Load() {
				t.Fatal("truncation handler was not reached")
			}
			if err == nil || !strings.Contains(err.Error(), io.ErrUnexpectedEOF.Error()) {
				t.Fatalf("EpisodeWithLimit() error = %v, want HTTP unexpected EOF", err)
			}
			assertStagingDirectoryEmpty(t, staging)
		})
	}
}

func TestEpisodeRemovesTemporaryFileAfterCancellationDuringResponseRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	staging := t.TempDir()
	enteredRead := make(chan struct{})
	client := clientWithTestResponseBody(&testResponseBody{
		data:          bytes.Repeat([]byte{'a'}, 512),
		waitForCancel: ctx,
		enteredRead:   enteredRead,
	})
	result := make(chan error, 1)
	go func() {
		_, err := EpisodeWithLimit(
			ctx, client,
			catalog.Episode{Enclosure: catalog.Enclosure{URL: "https://example.com/episode", Type: "audio/ogg"}},
			staging, 1024,
		)
		result <- err
	}()
	<-enteredRead
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("EpisodeWithLimit() error = %v, want context cancellation", err)
	}
	assertStagingDirectoryEmpty(t, staging)
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (roundTrip roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

type testResponseBody struct {
	data          []byte
	err           error
	waitForCancel context.Context
	enteredRead   chan struct{}
	once          sync.Once
}

func (body *testResponseBody) Read(buffer []byte) (int, error) {
	if len(body.data) > 0 {
		count := copy(buffer, body.data)
		body.data = body.data[count:]
		return count, nil
	}
	if body.waitForCancel != nil {
		body.once.Do(func() { close(body.enteredRead) })
		<-body.waitForCancel.Done()
		return 0, body.waitForCancel.Err()
	}
	return 0, body.err
}

func (*testResponseBody) Close() error { return nil }

func clientWithTestResponseBody(body io.ReadCloser) *http.Client {
	return &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{"Content-Type": []string{"audio/ogg"}},
			ContentLength: -1,
			Body:          body,
		}, nil
	})}
}

func assertStagingDirectoryEmpty(t *testing.T, staging string) {
	t.Helper()
	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed download left staging files: %v", entries)
	}
}
