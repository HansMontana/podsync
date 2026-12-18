package deviceport

import (
	"context"
	"fmt"
)

// CachedMediaCandidate is a disposable snapshot from a host-cache probe. Token
// is opaque to the application; retrieval still verifies the media checksum.
type CachedMediaCandidate struct {
	Size           int64
	Token          string
	LeaseID        uint64 // Opaque ID for this probe's cache-protection lease.
	VideoCandidate bool
}

type MediaSource string

const (
	MediaSourceCache   MediaSource = "cache"
	MediaSourceNetwork MediaSource = "network"
)

type MediaAcquisitionStage uint8

const (
	MediaAcquisitionCacheStarted MediaAcquisitionStage = iota + 1
	MediaAcquisitionCacheCompleted
	MediaAcquisitionDownloadStarted
	MediaAcquisitionDownloadProgress
	MediaAcquisitionDownloadCompleted
)

type MediaAcquisitionEvent struct {
	Stage      MediaAcquisitionStage
	Bytes      int64
	TotalBytes int64
	Err        error
}

type MediaAcquisitionReporter func(MediaAcquisitionEvent)

type MediaProcessingStage uint8

const (
	MediaProcessingStarted MediaProcessingStage = iota + 1
	MediaProcessingCompleted
)

type MediaProcessingEvent struct {
	Stage MediaProcessingStage
	Name  string
	Err   error
}

type MediaProcessingReporter func(MediaProcessingEvent)

// DownloadedMedia describes staged original or prepared media and its output
// extension. Extension is empty when source-derived naming is appropriate.
type DownloadedMedia struct {
	Path           string
	Extension      string
	Source         MediaSource
	VideoCandidate bool
	CacheOriginal  bool
}

type FileCopy struct {
	Source   string
	Relative string
}

type PlaylistFile struct {
	Relative string
	Content  []byte
}

type FileProgress struct {
	Phase      string
	Batch      int
	Started    bool
	Completed  int
	Total      int
	Relative   string
	Bytes      int64
	TotalBytes int64
	Unchanged  bool
	Err        error
}

type FileProgressFunc func(FileProgress)

type UnmanagedMediaDestinationError struct {
	Relative string
}

func (err *UnmanagedMediaDestinationError) Error() string {
	return fmt.Sprintf("refusing to use unmanaged media at %q; move it before syncing", err.Relative)
}

type FilePlan struct {
	Copies           []FileCopy
	Playlists        []PlaylistFile
	Keep             []string
	Deletes          []string
	ReplaceablePaths []string
	VerifyDevice     func() error
	// CopyPublished runs after one copy is completely installed and its
	// destination directory has been synchronized where supported.
	CopyPublished func(FileCopy) error
}

// DeviceFiles owns the device filesystem operations required by sync.
type DeviceFiles interface {
	// LoadManagedPaths reads committed ownership, excluding pending intent.
	LoadManagedPaths(root string) ([]string, error)
	// SaveCommittedManagedPaths persists established ownership paths.
	SaveCommittedManagedPaths(root string, paths []string) error
	ClearPendingManagedPaths(root string) error
	LoadMediaSignatures(root string) (map[string]string, error)
	SaveMediaSignatures(root string, signatures map[string]string) error
	BuildFilePlan(managed []string, copies []FileCopy, playlists []PlaylistFile, keep []string) (FilePlan, error)
	ApplyFilePlan(context.Context, string, FilePlan, FileProgressFunc) error
	SafeDevicePath(root, relative string, allowMissing bool) (string, error)
}
