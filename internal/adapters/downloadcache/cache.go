package downloadcache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HansMontana/podsync/internal/domain/catalog"
	"golang.org/x/sys/unix"
)

const (
	lockFilename = ".podsync-cache.lock"
	mediaSuffix  = ".media"
	metaSuffix   = ".json"
	tempPrefix   = ".podsync-cache-tmp-"
	cacheVersion = 1
	maxMetaSize  = 4096
)

var ErrBusy = errors.New("episode cache is busy")
var ErrCandidateUnavailable = errors.New("episode cache candidate is unavailable")

// Cache stores verified copies of original downloaded media on the host.
type Cache struct {
	directory     string
	maxBytes      int64
	operation     chan struct{}
	protectedMu   sync.Mutex
	protectedKeys map[string]int
	candidateUses map[uint64]string
	nextLeaseID   uint64

	prepareMu sync.Mutex
	prepared  bool
}

type metadata struct {
	Version        int    `json:"version"`
	Key            string `json:"key"`
	Size           int64  `json:"size"`
	SHA256         string `json:"sha256"`
	VideoCandidate bool   `json:"video_candidate"`
}

type mediaEntry struct {
	key     string
	size    int64
	modTime time.Time
}

func New(directory string, maxBytes int64) *Cache {
	return &Cache{
		directory: directory, maxBytes: maxBytes, operation: make(chan struct{}, 1),
		protectedKeys: make(map[string]int), candidateUses: make(map[uint64]string),
	}
}

// Store publishes a copy of the original media when it fits the configured
// capacity. Oversized files are simply left uncached.
func (cache *Cache) Store(ctx context.Context, episode catalog.Episode, sourcePath string, videoCandidate bool) (bool, error) {
	if cache == nil || cache.maxBytes <= 0 {
		return false, nil
	}
	if err := cache.prepare(); err != nil {
		return false, err
	}
	lock, err := cache.acquireContext(ctx)
	if err != nil {
		return false, err
	}
	defer cache.releaseContext(lock)

	sourceInfo, err := os.Stat(sourcePath)
	if err != nil {
		return false, fmt.Errorf("inspect source media for cache: %w", err)
	}
	if !sourceInfo.Mode().IsRegular() || sourceInfo.Size() <= 0 {
		return false, nil
	}
	if sourceInfo.Size() > cache.maxBytes {
		return false, nil
	}

	key := cache.key(episode)
	if cache.candidateProtected(key) {
		return false, nil
	}
	mediaPath, metaPath := cache.entryPathsForKey(key)
	if err := removePaths(mediaPath, metaPath); err != nil {
		return false, fmt.Errorf("replace existing cache entry: %w", err)
	}
	if err := cache.evictFor(sourceInfo.Size(), key); err != nil {
		return false, err
	}

	tempMedia, err := os.CreateTemp(cache.directory, tempPrefix)
	if err != nil {
		return false, fmt.Errorf("create temporary cached media: %w", err)
	}
	tempMediaPath := tempMedia.Name()
	defer os.Remove(tempMediaPath)

	source, err := os.Open(sourcePath)
	if err != nil {
		_ = tempMedia.Close()
		return false, fmt.Errorf("open source media for cache: %w", err)
	}
	digest := sha256.New()
	size, copyErr := copyContext(ctx, io.MultiWriter(tempMedia, digest), source)
	sourceCloseErr := source.Close()
	syncErr := tempMedia.Sync()
	tempCloseErr := tempMedia.Close()
	if copyErr != nil || sourceCloseErr != nil || syncErr != nil || tempCloseErr != nil {
		return false, errors.Join(
			wrapError("copy source media into cache", copyErr),
			wrapError("close source media", sourceCloseErr),
			wrapError("sync cached media", syncErr),
			wrapError("close cached media", tempCloseErr),
		)
	}
	if size <= 0 || size > cache.maxBytes {
		return false, nil
	}
	if err := cache.evictFor(size, key); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := os.Rename(tempMediaPath, mediaPath); err != nil {
		return false, fmt.Errorf("publish cached media: %w", err)
	}

	info := metadata{
		Version:        cacheVersion,
		Key:            key,
		Size:           size,
		SHA256:         hex.EncodeToString(digest.Sum(nil)),
		VideoCandidate: videoCandidate,
	}
	encoded, err := json.Marshal(info)
	if err != nil {
		return false, fmt.Errorf("encode cache metadata: %w", err)
	}
	if err := cache.publishMetadata(metaPath, encoded); err != nil {
		_ = removePaths(mediaPath, metaPath)
		return false, err
	}
	return true, nil
}

func (cache *Cache) entryPaths(episode catalog.Episode) (string, string) {
	return cache.entryPathsForKey(cache.key(episode))
}

func (cache *Cache) entryPathsForKey(key string) (string, string) {
	return filepath.Join(cache.directory, key+mediaSuffix), filepath.Join(cache.directory, key+metaSuffix)
}

func (cache *Cache) key(episode catalog.Episode) string {
	h := sha256.New()
	_, _ = io.WriteString(h, "podsync-download-cache-v1\x00")
	writeKeyPart(h, episode.Enclosure.URL)
	writeKeyPart(h, episode.Enclosure.Type)
	writeKeyPart(h, strconv.FormatInt(episode.Enclosure.Length, 10))
	return hex.EncodeToString(h.Sum(nil))
}

func (cache *Cache) protectCandidate(key string) uint64 {
	cache.protectedMu.Lock()
	for {
		cache.nextLeaseID++
		if cache.nextLeaseID == 0 {
			continue
		}
		if _, exists := cache.candidateUses[cache.nextLeaseID]; exists {
			continue
		}
		break
	}
	leaseID := cache.nextLeaseID
	cache.candidateUses[leaseID] = key
	cache.protectedKeys[key]++
	cache.protectedMu.Unlock()
	return leaseID
}

func (cache *Cache) releaseCandidate(episode catalog.Episode, leaseID uint64) {
	if leaseID == 0 {
		return
	}
	cache.protectedMu.Lock()
	key := cache.key(episode)
	if leasedKey, exists := cache.candidateUses[leaseID]; exists && leasedKey == key {
		delete(cache.candidateUses, leaseID)
		if cache.protectedKeys[key] <= 1 {
			delete(cache.protectedKeys, key)
		} else {
			cache.protectedKeys[key]--
		}
	}
	cache.protectedMu.Unlock()
}

// ReleaseCandidate consumes an outstanding probe lease when the candidate
// won't be retrieved, allowing later cache stores to evict its entry.
func (cache *Cache) ReleaseCandidate(episode catalog.Episode, leaseID uint64) {
	if cache == nil {
		return
	}
	cache.releaseCandidate(episode, leaseID)
}

func (cache *Cache) candidateProtected(key string) bool {
	cache.protectedMu.Lock()
	defer cache.protectedMu.Unlock()
	return cache.protectedKeys[key] > 0
}

func (cache *Cache) candidateLeaseActive(key string, leaseID uint64) bool {
	cache.protectedMu.Lock()
	defer cache.protectedMu.Unlock()
	return cache.candidateUses[leaseID] == key && leaseID != 0
}

func writeKeyPart(destination io.Writer, value string) {
	_, _ = io.WriteString(destination, strconv.Itoa(len(value)))
	_, _ = io.WriteString(destination, ":")
	_, _ = io.WriteString(destination, value)
	_, _ = io.WriteString(destination, "\x00")
}

func (cache *Cache) prepare() error {
	cache.prepareMu.Lock()
	defer cache.prepareMu.Unlock()
	if cache.prepared {
		return nil
	}
	lock, err := cache.acquire()
	if err != nil {
		return err
	}
	defer release(lock)
	if err := cache.cleanAndLimit(); err != nil {
		return err
	}
	cache.prepared = true
	return nil
}

func (cache *Cache) acquire() (*os.File, error) {
	if cache.directory == "" {
		return nil, fmt.Errorf("episode cache directory is empty")
	}
	if err := os.MkdirAll(cache.directory, 0o700); err != nil {
		return nil, fmt.Errorf("create episode cache directory: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(cache.directory, lockFilename), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open episode cache lock: %w", err)
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = lock.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, fmt.Errorf("%w: %s", ErrBusy, cache.directory)
		}
		return nil, fmt.Errorf("acquire episode cache lock: %w", err)
	}
	return lock, nil
}

func (cache *Cache) acquireContext(ctx context.Context) (*os.File, error) {
	select {
	case cache.operation <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	lock, err := cache.acquire()
	if err != nil {
		<-cache.operation
		return nil, err
	}
	return lock, nil
}

func (cache *Cache) releaseContext(lock *os.File) {
	release(lock)
	<-cache.operation
}

func release(lock *os.File) {
	if lock == nil {
		return
	}
	_ = unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	_ = lock.Close()
}

func (cache *Cache) cleanAndLimit() error {
	entries, err := os.ReadDir(cache.directory)
	if err != nil {
		return fmt.Errorf("read episode cache directory: %w", err)
	}
	keys := make(map[string]struct{})
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, tempPrefix) {
			if err := os.Remove(filepath.Join(cache.directory, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove incomplete cache file: %w", err)
			}
			continue
		}
		var key string
		switch {
		case strings.HasSuffix(name, mediaSuffix):
			key = strings.TrimSuffix(name, mediaSuffix)
		case strings.HasSuffix(name, metaSuffix):
			key = strings.TrimSuffix(name, metaSuffix)
		default:
			continue
		}
		if len(key) != sha256.Size*2 {
			continue
		}
		if _, err := hex.DecodeString(key); err != nil {
			continue
		}
		keys[key] = struct{}{}
	}
	for key := range keys {
		mediaPath, metaPath := cache.entryPathsForKey(key)
		mediaInfo, mediaErr := os.Lstat(mediaPath)
		metaInfo, metaErr := os.Lstat(metaPath)
		if errors.Is(mediaErr, os.ErrNotExist) || errors.Is(metaErr, os.ErrNotExist) || mediaErr != nil || metaErr != nil || !mediaInfo.Mode().IsRegular() || !metaInfo.Mode().IsRegular() {
			if err := removePaths(mediaPath, metaPath); err != nil {
				return fmt.Errorf("remove incomplete cache entry: %w", err)
			}
		}
	}
	return cache.evictFor(0, "")
}

func (cache *Cache) evictFor(incoming int64, protectedKey string) error {
	entries, err := os.ReadDir(cache.directory)
	if err != nil {
		return fmt.Errorf("read episode cache for eviction: %w", err)
	}
	media := make([]mediaEntry, 0, len(entries))
	var total int64
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, mediaSuffix) {
			continue
		}
		key := strings.TrimSuffix(name, mediaSuffix)
		if key == protectedKey || len(key) != sha256.Size*2 {
			continue
		}
		if _, err := hex.DecodeString(key); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect cached media for eviction: %w", err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if total > math.MaxInt64-info.Size() {
			return fmt.Errorf("cached media size overflows bytes")
		}
		total += info.Size()
		if !cache.candidateProtected(key) {
			media = append(media, mediaEntry{key: key, size: info.Size(), modTime: info.ModTime()})
		}
	}
	if incoming > cache.maxBytes {
		incoming = cache.maxBytes
	}
	if total <= cache.maxBytes-incoming {
		return nil
	}
	sort.Slice(media, func(i, j int) bool {
		if media[i].modTime.Equal(media[j].modTime) {
			return media[i].key < media[j].key
		}
		return media[i].modTime.Before(media[j].modTime)
	})
	for _, entry := range media {
		if total <= cache.maxBytes-incoming {
			break
		}
		mediaPath, metaPath := cache.entryPathsForKey(entry.key)
		if err := removePaths(mediaPath, metaPath); err != nil {
			return fmt.Errorf("evict cached media: %w", err)
		}
		total -= entry.size
	}
	if total > cache.maxBytes-incoming {
		return fmt.Errorf("episode cache could not free enough space")
	}
	return nil
}

func (cache *Cache) publishMetadata(path string, contents []byte) error {
	temp, err := os.CreateTemp(cache.directory, tempPrefix)
	if err != nil {
		return fmt.Errorf("create temporary cache metadata: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.Write(contents); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write cache metadata: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync cache metadata: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close cache metadata: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("publish cache metadata: %w", err)
	}
	return nil
}

func (cache *Cache) invalidate(episode catalog.Episode, reason string) error {
	mediaPath, metaPath := cache.entryPaths(episode)
	if err := removePaths(mediaPath, metaPath); err != nil {
		return fmt.Errorf("%s; remove invalid cache entry: %w", reason, err)
	}
	return fmt.Errorf("%s", reason)
}

func removePaths(paths ...string) error {
	var errs []error
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func copyContext(ctx context.Context, destination io.Writer, source io.Reader) (int64, error) {
	buffer := make([]byte, 128*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		count, readErr := source.Read(buffer)
		if count > 0 {
			written, writeErr := destination.Write(buffer[:count])
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
			if written != count {
				return total, io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
}

func wrapError(message string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", message, err)
}
