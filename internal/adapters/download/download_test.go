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
	"sync"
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

func TestEpisodeRejectsFailedResponse(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()

	if _, err := Episode(context.Background(), server.Client(), catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL}}, t.TempDir()); err == nil {
		t.Fatal("Episode() accepted a failed response")
	}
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
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/ogg")
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short audio"))
	}))
	defer server.Close()
	staging := t.TempDir()

	_, err := EpisodeWithLimit(
		context.Background(), server.Client(),
		catalog.Episode{Enclosure: catalog.Enclosure{URL: server.URL, Type: "audio/ogg"}},
		staging, 1024,
	)
	if err == nil {
		t.Fatal("EpisodeWithLimit() accepted a response shorter than its HTTP Content-Length")
	}
	assertStagingDirectoryEmpty(t, staging)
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
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{"audio/ogg"}},
			Body:       body,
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
