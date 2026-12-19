package download

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

var ErrUnsupportedMedia = errors.New("unsupported media type")
var ErrDownloadTooLarge = errors.New("download exceeds the maximum allowed size")

// DefaultMaxEpisodeDownloadSize is the default maximum for one episode download.
const DefaultMaxEpisodeDownloadSize int64 = 3 << 30

type UnsupportedMediaError struct {
	ContentType string
	Detected    string
}

func (e *UnsupportedMediaError) Error() string {
	if e.Detected != "" {
		return fmt.Sprintf("%v: response is %s", ErrUnsupportedMedia, e.Detected)
	}
	return fmt.Sprintf("%v: response is %s", ErrUnsupportedMedia, e.ContentType)
}

func (e *UnsupportedMediaError) Unwrap() error { return ErrUnsupportedMedia }

// Episode downloads audio into host-side staging storage.
func Episode(ctx context.Context, client *http.Client, e catalog.Episode, stagingDir string) (path string, err error) {
	return EpisodeWithLimit(ctx, client, e, stagingDir, DefaultMaxEpisodeDownloadSize)
}

// EpisodeWithLimit downloads one episode using a maximum response size in bytes.
func EpisodeWithLimit(ctx context.Context, client *http.Client, e catalog.Episode, stagingDir string, maxSize int64) (path string, err error) {
	path, _, err = EpisodeWithVideoCandidate(ctx, client, e, stagingDir, maxSize, false)
	return path, err
}

func EpisodeWithVideoCandidate(ctx context.Context, client *http.Client, e catalog.Episode, stagingDir string, maxSize int64, allowVideo bool) (path string, videoCandidate bool, err error) {
	return EpisodeWithVideoCandidateProgress(ctx, client, e, stagingDir, maxSize, allowVideo, nil)
}

func EpisodeWithVideoCandidateProgress(ctx context.Context, client *http.Client, e catalog.Episode, stagingDir string, maxSize int64, allowVideo bool, progress ProgressReporter) (path string, videoCandidate bool, err error) {
	if maxSize <= 0 {
		return "", false, fmt.Errorf("maximum download size must be positive")
	}
	path, err = episodeWithOptions(ctx, client, e, stagingDir, maxSize, allowVideo, &videoCandidate, progress)
	return path, videoCandidate, err
}

func episode(ctx context.Context, client *http.Client, e catalog.Episode, stagingDir string, maxSize int64) (path string, err error) {
	path, err = episodeWithOptions(ctx, client, e, stagingDir, maxSize, false, nil, nil)
	return path, err
}

func episodeWithOptions(ctx context.Context, client *http.Client, e catalog.Episode, stagingDir string, maxSize int64, allowVideo bool, videoCandidate *bool, progress ProgressReporter) (path string, err error) {
	if e.Enclosure.URL == "" {
		return "", fmt.Errorf("episode has no audio URL")
	}
	if err := catalog.ValidateRemoteURL(e.Enclosure.URL); err != nil {
		return "", fmt.Errorf("validate audio URL: %w", err)
	}
	if client == nil {
		return "", fmt.Errorf("download episode: HTTP client is required")
	}
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", fmt.Errorf("create staging directory: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.Enclosure.URL, nil)
	if err != nil {
		return "", fmt.Errorf("create audio request: %w", err)
	}
	response, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download episode: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download episode: unexpected HTTP status %s", response.Status)
	}
	if response.ContentLength > maxSize {
		return "", fmt.Errorf("%w: %d bytes", ErrDownloadTooLarge, response.ContentLength)
	}
	contentType := response.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(contentType)
	declaredAudio := strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.Enclosure.Type)), "audio/")
	declaredType := strings.ToLower(strings.TrimSpace(e.Enclosure.Type))
	if strings.HasPrefix(declaredType, "video/") || declaredType == "application/mp4" {
		return "", &UnsupportedMediaError{ContentType: declaredType}
	}
	responseIsVideo := strings.HasPrefix(strings.ToLower(mediaType), "video/") || mediaType == "application/mp4"
	if responseIsVideo {
		if !allowVideo || !declaredAudio {
			return "", &UnsupportedMediaError{ContentType: mediaType}
		}
		if videoCandidate != nil {
			*videoCandidate = true
		}
	}
	if isKnownNonAudioType(mediaType) ||
		(mediaType != "" && !strings.HasPrefix(strings.ToLower(mediaType), "audio/") && !genericBinaryType(mediaType) && !(declaredAudio && mediaType == "text/plain")) {
		if !(allowVideo && declaredAudio && responseIsVideo) {
			return "", &UnsupportedMediaError{ContentType: mediaType}
		}
	}
	prefix := make([]byte, 512)
	n, readErr := io.ReadFull(response.Body, prefix)
	totalBytes := response.ContentLength
	if totalBytes < 0 {
		totalBytes = 0
	}
	reportPrefix := func() {
		if progress != nil && n > 0 {
			progress(Progress{Bytes: int64(n), TotalBytes: totalBytes})
		}
	}
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		reportPrefix()
		return "", fmt.Errorf("read media header: %w", readErr)
	}
	detected := http.DetectContentType(prefix[:n])
	looksLikeMP4 := n >= 8 && bytes.Equal(prefix[4:8], []byte("ftyp"))
	if isKnownNonAudioType(detected) {
		reportPrefix()
		return "", &UnsupportedMediaError{ContentType: mediaType, Detected: detected}
	}
	videoDetected := (strings.HasPrefix(detected, "video/") && declaredType != "audio/mp4") || (looksLikeMP4 && declaredType != "audio/mp4")
	if videoDetected {
		if !allowVideo || !declaredAudio {
			reportPrefix()
			return "", &UnsupportedMediaError{ContentType: mediaType, Detected: detected}
		}
		if videoCandidate != nil {
			*videoCandidate = true
		}
	}

	file, err := os.CreateTemp(stagingDir, "podsync-download-*")
	if err != nil {
		reportPrefix()
		return "", fmt.Errorf("create staging file: %w", err)
	}
	stagedPath := file.Name()
	path = stagedPath
	defer func() {
		if err != nil {
			_ = os.Remove(stagedPath)
		}
	}()

	remaining := maxSize - int64(n)
	var body io.Reader = io.LimitReader(response.Body, remaining+1)
	var measured *progressReader
	if progress != nil {
		measured = newProgressReader(body, int64(n), totalBytes, progress)
		body = io.LimitReader(measured, remaining+1)
	}
	bytesWritten, err := io.Copy(file, io.MultiReader(bytes.NewReader(prefix[:n]), body))
	if measured != nil {
		measured.Flush()
	}
	if err != nil {
		_ = file.Close()
		return "", fmt.Errorf("write staged episode: %w", err)
	}
	if bytesWritten > maxSize {
		_ = file.Close()
		return "", fmt.Errorf("%w: more than %d bytes", ErrDownloadTooLarge, maxSize)
	}
	if bytesWritten == 0 {
		_ = file.Close()
		return "", fmt.Errorf("download is empty")
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("close staged episode: %w", err)
	}
	return path, nil
}

func isKnownNonAudioType(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "text/html", "text/xml", "application/xml", "application/xhtml+xml", "application/json", "application/javascript":
		return true
	default:
		return false
	}
}

func genericBinaryType(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "application/octet-stream", "binary/octet-stream", "application/ogg":
		return true
	default:
		return false
	}
}
