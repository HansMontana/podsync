package downloadcache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
)

// StagingError identifies failures writing a cache copy to the caller's
// staging directory. Cache-source failures remain recoverable cache misses.
type StagingError struct {
	err error
}

func (err *StagingError) Error() string { return err.err.Error() }

func (err *StagingError) Unwrap() error { return err.err }

func newStagingError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return &StagingError{err: fmt.Errorf("%s: %w", operation, err)}
}

type stagingWriter struct {
	file *os.File
}

func (writer stagingWriter) Write(contents []byte) (int, error) {
	written, err := writer.file.Write(contents)
	if err != nil {
		return written, newStagingError("write staged cache copy", err)
	}
	if written != len(contents) {
		return written, newStagingError("write staged cache copy", io.ErrShortWrite)
	}
	return written, nil
}

// Probe checks whether a structurally valid cache entry is available without
// copying or hashing its media. Each returned candidate owns a separate lease
// and is protected from eviction until it is loaded or explicitly released.
func (cache *Cache) Probe(ctx context.Context, episode catalog.Episode) (deviceport.CachedMediaCandidate, bool, error) {
	if cache == nil || cache.maxBytes <= 0 {
		return deviceport.CachedMediaCandidate{}, false, nil
	}
	if err := ctx.Err(); err != nil {
		return deviceport.CachedMediaCandidate{}, false, err
	}
	if err := cache.prepare(); err != nil {
		return deviceport.CachedMediaCandidate{}, false, err
	}
	lock, err := cache.acquireContext(ctx)
	if err != nil {
		return deviceport.CachedMediaCandidate{}, false, err
	}
	defer cache.releaseContext(lock)

	info, contents, hit, err := cache.readCandidate(episode)
	if err != nil || !hit {
		return deviceport.CachedMediaCandidate{}, hit, err
	}
	leaseID := cache.protectCandidate(cache.key(episode))
	return deviceport.CachedMediaCandidate{Size: info.Size, Token: string(contents), LeaseID: leaseID, VideoCandidate: info.VideoCandidate}, true, nil
}

// Load retrieves a verified original media file into staging. A normal cache
// miss returns hit=false and no error.
func (cache *Cache) Load(ctx context.Context, episode catalog.Episode, stagingDir string) (path string, videoCandidate, hit bool, err error) {
	candidate, hit, err := cache.Probe(ctx, episode)
	if err != nil || !hit {
		return "", false, false, err
	}
	path, videoCandidate, err = cache.LoadCandidate(ctx, episode, candidate, stagingDir)
	if err != nil {
		return "", false, false, err
	}
	return path, videoCandidate, true, nil
}

// LoadCandidate retrieves a previously probed entry, revalidating its current
// file state and verifying its checksum while copying into staging.
func (cache *Cache) LoadCandidate(ctx context.Context, episode catalog.Episode, candidate deviceport.CachedMediaCandidate, stagingDir string) (path string, videoCandidate bool, err error) {
	if cache == nil {
		return "", false, ErrCandidateUnavailable
	}
	defer cache.releaseCandidate(episode, candidate.LeaseID)
	if cache.maxBytes <= 0 {
		return "", false, ErrCandidateUnavailable
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if err := cache.prepare(); err != nil {
		return "", false, err
	}
	lock, err := cache.acquireContext(ctx)
	if err != nil {
		return "", false, err
	}
	defer cache.releaseContext(lock)
	if !cache.candidateLeaseActive(cache.key(episode), candidate.LeaseID) {
		return "", false, fmt.Errorf("%w: probe lease is no longer active", ErrCandidateUnavailable)
	}

	info, err := cache.candidateMetadata(episode, candidate)
	if err != nil {
		return "", false, err
	}
	mediaPath, metaPath := cache.entryPaths(episode)
	mediaInfo, mediaErr := os.Lstat(mediaPath)
	metaInfo, metaErr := os.Lstat(metaPath)
	if errors.Is(metaErr, os.ErrNotExist) {
		return "", false, fmt.Errorf("%w: %q", ErrCandidateUnavailable, episode.Title)
	}
	if metaErr != nil {
		return "", false, fmt.Errorf("inspect cache metadata: %w", metaErr)
	}
	if !metaInfo.Mode().IsRegular() || metaInfo.Size() > maxMetaSize {
		return "", false, cache.invalidate(episode, "cache candidate metadata changed after comparison")
	}
	currentMetadata, err := os.ReadFile(metaPath)
	if err != nil {
		return "", false, fmt.Errorf("revalidate cache candidate metadata: %w", err)
	}
	if !bytes.Equal(currentMetadata, []byte(candidate.Token)) {
		return "", false, fmt.Errorf("%w: entry metadata changed after comparison", ErrCandidateUnavailable)
	}
	if errors.Is(mediaErr, os.ErrNotExist) {
		return "", false, cache.invalidate(episode, "cache candidate media disappeared after comparison")
	}
	if mediaErr != nil {
		return "", false, fmt.Errorf("inspect cached media: %w", mediaErr)
	}
	if !mediaInfo.Mode().IsRegular() || mediaInfo.Size() != info.Size {
		return "", false, cache.invalidate(episode, "cache candidate media changed after comparison")
	}
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", false, newStagingError("create staging directory for cache hit", err)
	}
	staged, err := os.CreateTemp(stagingDir, "podsync-cache-hit-*")
	if err != nil {
		return "", false, newStagingError("create staged cache copy", err)
	}
	stagedPath := staged.Name()
	removeStaged := true
	defer func() {
		if removeStaged {
			_ = os.Remove(stagedPath)
		}
	}()

	source, err := os.Open(mediaPath)
	if err != nil {
		closeErr := staged.Close()
		return "", false, errors.Join(
			cache.invalidate(episode, fmt.Sprintf("open cached media: %v", err)),
			newStagingError("close staged cache copy", closeErr),
		)
	}
	digest := sha256.New()
	size, copyErr := copyContext(ctx, io.MultiWriter(stagingWriter{file: staged}, digest), source)
	sourceCloseErr := source.Close()
	syncErr := staged.Sync()
	stagedCloseErr := staged.Close()
	if copyErr != nil || sourceCloseErr != nil || syncErr != nil || stagedCloseErr != nil {
		return "", false, errors.Join(
			wrapError("copy cached media", copyErr),
			wrapError("close cached media", sourceCloseErr),
			newStagingError("sync staged cache copy", syncErr),
			newStagingError("close staged cache copy", stagedCloseErr),
		)
	}
	if size != info.Size || hex.EncodeToString(digest.Sum(nil)) != info.SHA256 {
		return "", false, cache.invalidate(episode, "cached media checksum mismatch")
	}
	// Access time is represented by modification time so LRU works on filesystems
	// that do not reliably expose access times.
	now := time.Now()
	_ = os.Chtimes(mediaPath, now, now)
	removeStaged = false
	return stagedPath, info.VideoCandidate, nil
}

func (cache *Cache) readCandidate(episode catalog.Episode) (metadata, []byte, bool, error) {
	mediaPath, metaPath := cache.entryPaths(episode)
	mediaInfo, mediaErr := os.Lstat(mediaPath)
	metaInfo, metaErr := os.Lstat(metaPath)
	if errors.Is(mediaErr, os.ErrNotExist) && errors.Is(metaErr, os.ErrNotExist) {
		return metadata{}, nil, false, nil
	}
	if mediaErr != nil && !errors.Is(mediaErr, os.ErrNotExist) {
		return metadata{}, nil, false, fmt.Errorf("inspect cached media: %w", mediaErr)
	}
	if metaErr != nil && !errors.Is(metaErr, os.ErrNotExist) {
		return metadata{}, nil, false, fmt.Errorf("inspect cache metadata: %w", metaErr)
	}
	if mediaErr != nil || metaErr != nil || !mediaInfo.Mode().IsRegular() || !metaInfo.Mode().IsRegular() || metaInfo.Size() > maxMetaSize {
		return metadata{}, nil, false, cache.invalidate(episode, "incomplete or invalid cache entry")
	}
	contents, err := os.ReadFile(metaPath)
	if err != nil {
		return metadata{}, nil, false, fmt.Errorf("read cache metadata: %w", err)
	}
	var info metadata
	if err := json.Unmarshal(contents, &info); err != nil {
		return metadata{}, nil, false, cache.invalidate(episode, fmt.Sprintf("decode cache metadata: %v", err))
	}
	if err := cache.validateMetadata(episode, info, mediaInfo.Size()); err != nil {
		return metadata{}, nil, false, err
	}
	return info, contents, true, nil
}

func (cache *Cache) candidateMetadata(episode catalog.Episode, candidate deviceport.CachedMediaCandidate) (metadata, error) {
	var info metadata
	if candidate.Size <= 0 || candidate.Size > cache.maxBytes || len(candidate.Token) == 0 || len(candidate.Token) > maxMetaSize {
		return metadata{}, fmt.Errorf("%w: invalid candidate metadata", ErrCandidateUnavailable)
	}
	if err := json.Unmarshal([]byte(candidate.Token), &info); err != nil {
		return metadata{}, fmt.Errorf("%w: decode candidate metadata: %v", ErrCandidateUnavailable, err)
	}
	if err := cache.validateMetadata(episode, info, candidate.Size); err != nil {
		return metadata{}, err
	}
	if info.VideoCandidate != candidate.VideoCandidate {
		return metadata{}, fmt.Errorf("%w: candidate video classification changed", ErrCandidateUnavailable)
	}
	return info, nil
}

func (cache *Cache) validateMetadata(episode catalog.Episode, info metadata, mediaSize int64) error {
	if info.Version != cacheVersion || info.Key != cache.key(episode) || info.Size <= 0 || info.Size > cache.maxBytes || len(info.SHA256) != sha256.Size*2 || mediaSize != info.Size {
		return cache.invalidate(episode, "cache metadata does not match media")
	}
	if _, err := hex.DecodeString(info.SHA256); err != nil {
		return cache.invalidate(episode, "cache metadata has an invalid checksum")
	}
	return nil
}
