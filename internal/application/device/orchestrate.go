package device

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

type ProgressFunc func(completed, total int, current catalog.Episode, reused bool)
type WarningFunc func(message string)

type EpisodeSyncOptions struct {
	VerifyMedia         bool
	VerifyDevice        func() error
	BeforeMediaMutation func() error
	MediaOps            MediaOperations
	Files               DeviceFiles
	EpisodePaths        map[string]string
	SkippedEpisodePaths map[string]string
	PathReplacements    map[string]string
	RetainedPaths       map[string]struct{}
	PreservePaths       []string
	BeforeFilePlan      func() error // Runs before each batch applies its device file plan.
	BeforeFinalFilePlan func() error // Runs once before the complete playlists and deletions are applied.
}

const existingReadAttempts = 3

const (
	chunkTargetBytes  = int64(5 * 1024 * 1024 * 1024)
	chunkEpisodeLimit = 200
)

// Episodes downloads selected episodes to host staging, then applies the
// complete device file plan. Device deletions happen only after all downloads
// and device writes succeed.
func Episodes(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, resolver PathResolver, options EpisodeSyncOptions) error {
	return EpisodesWithResolverAndProgressAndWarnings(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, nil, resolver, options, nil, nil, nil)
}

func EpisodesWithProgress(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc) error {
	return EpisodesWithResolverAndProgressAndWarnings(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, options, progress, fileProgress, nil)
}

// EpisodesWithProgressAndWarnings continues past unreadable existing device
// files, warning the caller when it must retain or replace one.
func EpisodesWithProgressAndWarnings(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) error {
	return EpisodesWithResolverAndProgressAndWarnings(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, options, progress, fileProgress, warning)
}

func EpisodesWithResolverAndProgressAndWarnings(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) error {
	return EpisodesWithResolverAndProgressAndWarningsWithOptions(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, options, progress, fileProgress, warning)
}

func EpisodesWithResolverAndProgressAndWarningsWithOptions(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) error {
	_, err := EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, options, progress, fileProgress, warning)
	return err
}

func EpisodesWithResolverAndProgressAndWarningsWithOptionsResult(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, options EpisodeSyncOptions, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) (EpisodeSyncResult, error) {
	if options.MediaOps == nil {
		return EpisodeSyncResult{}, fmt.Errorf("media operations are required")
	}
	if options.Files == nil {
		return EpisodeSyncResult{}, fmt.Errorf("device files are required")
	}
	if options.EpisodePaths == nil {
		options.EpisodePaths = make(map[string]string)
	}
	if options.SkippedEpisodePaths == nil {
		options.SkippedEpisodePaths = make(map[string]string)
	}
	if options.PathReplacements == nil {
		options.PathReplacements = make(map[string]string)
	}
	if options.RetainedPaths == nil {
		options.RetainedPaths = make(map[string]struct{})
	}
	if err := ctx.Err(); err != nil {
		return EpisodeSyncResult{}, err
	}
	preparationProgress := newPreparationProgress(len(episodes), resolver, progress)
	signatures, err := options.Files.LoadMediaSignatures(deviceRoot)
	if err != nil {
		return EpisodeSyncResult{}, fmt.Errorf("load media signatures: %w", err)
	}
	chunks, err := missingEpisodeChunks(deviceRoot, episodes, resolver, signatures, options.Files)
	if err != nil {
		return EpisodeSyncResult{}, fmt.Errorf("plan episode chunks: %w", err)
	}
	pending, err := options.Files.LoadPendingManagedPaths(deviceRoot)
	if err != nil {
		return EpisodeSyncResult{}, fmt.Errorf("load pending episode ownership: %w", err)
	}
	pendingActive := len(pending) > 0
	pendingPaths := appendUniquePaths(pending, pendingManagedPaths(episodes, playlists, resolver, options.PreservePaths))
	if len(pendingPaths) > 0 {
		if err := ctx.Err(); err != nil {
			return EpisodeSyncResult{}, err
		}
		if err := options.Files.SavePendingManagedPaths(deviceRoot, pendingPaths); err != nil {
			return EpisodeSyncResult{}, fmt.Errorf("save pending episode ownership: %w", err)
		}
		pendingActive = true
	}
	if len(chunks) <= 1 {
		skipped := make(map[string]struct{})
		changed, err := syncEpisodeBatch(ctx, client, stagingDir, deviceRoot, episodes, playlists, managed, feedNames, resolver, signatures, options, skipped, preparationProgress.Report, fileProgress, warning)
		if err != nil {
			return EpisodeSyncResult{}, err
		}
		if pendingActive {
			if err := options.Files.ClearPendingManagedPaths(deviceRoot); err != nil {
				return EpisodeSyncResult{}, fmt.Errorf("clear pending episode ownership: %w", err)
			}
		}
		if err := saveEpisodeSignatures(deviceRoot, episodes, signatures, options, resolver); err != nil {
			return EpisodeSyncResult{}, err
		}
		return EpisodeSyncResult{MediaChanged: changed}, nil
	}
	skipped := make(map[string]struct{})
	mediaChanged := false

	for _, chunk := range chunks {
		changed, err := syncEpisodeBatch(ctx, client, stagingDir, deviceRoot, chunk, nil, nil, feedNames, resolver, signatures, options, skipped, preparationProgress.Report, fileProgress, warning)
		if err != nil {
			return EpisodeSyncResult{}, fmt.Errorf("apply episode chunk: %w", err)
		}
		mediaChanged = mediaChanged || changed
	}
	remaining := make([]catalog.Episode, 0, len(episodes))
	for _, current := range episodes {
		if _, wasSkipped := skipped[resolver.RelativePathFor(current)]; !wasSkipped {
			remaining = append(remaining, current)
		}
	}
	changed, err := syncEpisodeBatch(ctx, client, stagingDir, deviceRoot, remaining, playlists, managed, feedNames, resolver, signatures, options, skipped, preparationProgress.Report, fileProgress, warning)
	if err != nil {
		return EpisodeSyncResult{}, err
	}
	mediaChanged = mediaChanged || changed
	if err := options.Files.ClearPendingManagedPaths(deviceRoot); err != nil {
		return EpisodeSyncResult{}, fmt.Errorf("clear pending episode ownership: %w", err)
	}
	if err := saveEpisodeSignatures(deviceRoot, episodes, signatures, options, resolver); err != nil {
		return EpisodeSyncResult{}, err
	}
	return EpisodeSyncResult{MediaChanged: mediaChanged}, nil
}

func pendingManagedPaths(episodes []catalog.Episode, playlists []PlaylistFile, resolver PathResolver, preserve []string) []string {
	paths := make([]string, 0, len(episodes)+len(playlists)+len(preserve))
	for _, current := range episodes {
		paths = append(paths, resolver.RelativePathFor(current))
	}
	for _, playlist := range playlists {
		if playlist.Relative != "Podsync/managed-files.txt" {
			paths = append(paths, playlist.Relative)
		}
	}
	paths = appendUniquePaths(paths, preserve)
	return paths
}

func appendUniquePaths(paths, additions []string) []string {
	result := append([]string(nil), paths...)
	seen := make(map[string]struct{}, len(result)+len(additions))
	for _, path := range result {
		seen[path] = struct{}{}
	}
	for _, path := range additions {
		if _, exists := seen[path]; exists {
			continue
		}
		result = append(result, path)
		seen[path] = struct{}{}
	}
	return result
}

func syncEpisodeBatch(ctx context.Context, client *http.Client, stagingDir, deviceRoot string, episodes []catalog.Episode, playlists []PlaylistFile, managed []string, feedNames map[int64]string, resolver PathResolver, signatures map[string]string, options EpisodeSyncOptions, skipped map[string]struct{}, progress ProgressFunc, fileProgress FileProgressFunc, warning WarningFunc) (bool, error) {
	var copies []FileCopy
	var keep []string
	var staged []string
	defer func() {
		for _, path := range staged {
			_ = os.Remove(path)
		}
	}()

	for _, current := range episodes {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		default:
		}
		relative := resolvedEpisodePath(current, resolver, options.EpisodePaths)
		exists, err := reusableFile(deviceRoot, relative, resolver.SourcePathFor(current), current, signatures, options.Files)
		if err != nil {
			return false, fmt.Errorf("inspect existing episode %q: %w", current.Title, err)
		}
		if exists {
			changed := false
			if !isMP3(current, relative) {
				keep = append(keep, relative)
				if progress != nil {
					progress(len(keep)+len(copies), len(episodes), current, true)
				}
				continue
			}
			if !options.VerifyMedia {
				keep = append(keep, relative)
				if progress != nil {
					progress(len(keep)+len(copies), len(episodes), current, true)
				}
				continue
			}
			if isMP3(current, relative) {
				needsNormalization := true
				var readErr *existingReadError
				if err := retryExistingRead(ctx, func() error {
					var err error
					needsNormalization, err = options.MediaOps.NeedsNormalization(filepath.Join(deviceRoot, filepath.FromSlash(relative)), current)
					return err
				}); err != nil {
					if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						return false, err
					}
					readErr = &existingReadError{err: err}
				}
				if readErr == nil && !needsNormalization {
					keep = append(keep, relative)
					if progress != nil {
						progress(len(keep)+len(copies), len(episodes), current, true)
					}
					continue
				}

				var stagedPath string
				if readErr == nil {
					stageErr := retryExistingRead(ctx, func() error {
						var err error
						stagedPath, err = stageExisting(deviceRoot, relative, stagingDir, options.Files)
						return err
					})
					if stageErr != nil {
						if errors.Is(stageErr, context.Canceled) || errors.Is(stageErr, context.DeadlineExceeded) {
							return false, stageErr
						}
						var typedReadErr *existingReadError
						if !errors.As(stageErr, &typedReadErr) {
							return false, fmt.Errorf("stage existing episode %q: %w", current.Title, stageErr)
						}
						readErr = typedReadErr
					}
				}
				if readErr != nil {
					warn(warning, fmt.Sprintf("unreadable existing episode %q: %v; redownloading", current.Title, readErr))
					downloaded, _, err := options.MediaOps.DownloadEpisode(ctx, client, current, stagingDir)
					if err != nil {
						keep = append(keep, relative)
						skipped[relative] = struct{}{}
						options.SkippedEpisodePaths[current.IdentityKey()] = relative
						warn(warning, fmt.Sprintf("could not redownload %q: %v; keeping existing file", current.Title, err))
						continue
					}
					stagedPath = downloaded.Path
					staged = append(staged, stagedPath)
					target, targetErr := downloadedPath(resolver, current, downloaded)
					if targetErr != nil {
						return false, targetErr
					}
					if isMP3(current, target) {
						if _, metadataErr := options.MediaOps.NormalizeMP3(stagedPath, feedNames[current.FeedID], current); metadataErr != nil {
							return false, fmt.Errorf("normalize metadata for %q: %w", current.Title, metadataErr)
						}
					}
					recordDownloadedPath(options, resolver, current, relative, target)
					copies = append(copies, FileCopy{Source: stagedPath, Relative: target})
					if progress != nil {
						progress(len(keep)+len(copies), len(episodes), current, false)
					}
					continue
				}
				staged = append(staged, stagedPath)
				var metadataErr error
				changed, metadataErr = options.MediaOps.NormalizeMP3(stagedPath, feedNames[current.FeedID], current)
				if metadataErr != nil {
					return false, fmt.Errorf("normalize metadata for %q: %w", current.Title, metadataErr)
				}
				if changed {
					copies = append(copies, FileCopy{Source: stagedPath, Relative: relative})
				} else {
					keep = append(keep, relative)
				}
			} else {
				keep = append(keep, relative)
			}
			if progress != nil {
				progress(len(keep)+len(copies), len(episodes), current, !changed)
			}
			continue
		}

		downloaded, unsupported, err := options.MediaOps.DownloadEpisode(ctx, client, current, stagingDir)
		if err != nil {
			if unsupported {
				skipped[relative] = struct{}{}
				options.SkippedEpisodePaths[current.IdentityKey()] = relative
				warn(warning, fmt.Sprintf("skipping %q: %v", current.Title, err))
				continue
			}
			return false, fmt.Errorf("stage episode %q: %w", current.Title, err)
		}
		staged = append(staged, downloaded.Path)
		target, err := downloadedPath(resolver, current, downloaded)
		if err != nil {
			return false, err
		}
		if isMP3(current, target) {
			if _, metadataErr := options.MediaOps.NormalizeMP3(downloaded.Path, feedNames[current.FeedID], current); metadataErr != nil {
				return false, fmt.Errorf("normalize metadata for %q: %w", current.Title, metadataErr)
			}
		}
		recordDownloadedPath(options, resolver, current, relative, target)
		copies = append(copies, FileCopy{Source: downloaded.Path, Relative: target})
		if progress != nil {
			progress(len(keep)+len(copies), len(episodes), current, false)
		}
	}

	retained, err := managedPathsForSkippedEpisodes(deviceRoot, managed, skipped, options.Files)
	if err != nil {
		return false, fmt.Errorf("retain previously managed episodes: %w", err)
	}
	for _, relative := range retained {
		options.RetainedPaths[relative] = struct{}{}
	}
	if managed != nil || playlists != nil {
		reconcileSkippedEpisodePaths(options, skipped, retained)
	}
	keep = appendUniquePaths(keep, retained)
	planPlaylists := filterSkippedPlaylists(playlists, skipped, retained, options.PathReplacements)
	if len(copies) > 0 {
		pending, err := options.Files.LoadPendingManagedPaths(deviceRoot)
		if err != nil {
			return false, fmt.Errorf("load pending output ownership: %w", err)
		}
		for _, copy := range copies {
			pending = appendUniquePaths(pending, []string{copy.Relative})
		}
		if err := options.Files.SavePendingManagedPaths(deviceRoot, pending); err != nil {
			return false, fmt.Errorf("save pending output ownership: %w", err)
		}
	}
	keep = appendUniquePaths(keep, options.PreservePaths)
	plan, err := options.Files.BuildFilePlan(managed, copies, planPlaylists, keep)
	if err != nil {
		return false, fmt.Errorf("build episode sync plan with preserved paths: %w", err)
	}
	if options.VerifyDevice != nil {
		if err := options.VerifyDevice(); err != nil {
			return false, fmt.Errorf("verify device before file application: %w", err)
		}
		plan.VerifyDevice = options.VerifyDevice
	}
	if options.BeforeFilePlan != nil {
		if err := options.BeforeFilePlan(); err != nil {
			return false, fmt.Errorf("prepare file plan: %w", err)
		}
	}
	if (managed != nil || playlists != nil) && options.BeforeFinalFilePlan != nil {
		if err := options.BeforeFinalFilePlan(); err != nil {
			return false, fmt.Errorf("prepare final file plan: %w", err)
		}
	}
	if err := prepareMediaMutation(plan, options); err != nil {
		return false, err
	}
	if err := options.Files.ApplyFilePlan(ctx, deviceRoot, plan, fileProgress); err != nil {
		return false, fmt.Errorf("apply episode sync plan: %w", err)
	}
	return mediaChanged(plan), nil
}

func retryExistingRead(ctx context.Context, operation func() error) error {
	var err error
	for attempt := 1; attempt <= existingReadAttempts; attempt++ {
		err = operation()
		if err == nil {
			return nil
		}
		if attempt == existingReadAttempts {
			break
		}
		timer := time.NewTimer(time.Duration(attempt) * 250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

func stageExisting(deviceRoot, relative, stagingDir string, files DeviceFiles) (string, error) {
	sourcePath, err := files.SafeDevicePath(deviceRoot, relative, false)
	if err != nil {
		return "", err
	}
	input, err := os.Open(sourcePath)
	if err != nil {
		return "", &existingReadError{err: err}
	}
	defer input.Close()
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", err
	}
	output, err := os.CreateTemp(stagingDir, "podsync-existing-*")
	if err != nil {
		return "", err
	}
	path := output.Name()
	reader := &existingReader{reader: input}
	if _, err := io.Copy(output, reader); err != nil {
		if reader.err != nil {
			_ = output.Close()
			_ = os.Remove(path)
			return "", &existingReadError{err: reader.err}
		}
		_ = output.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := output.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

type existingReadError struct{ err error }

func (e *existingReadError) Error() string { return e.err.Error() }
func (e *existingReadError) Unwrap() error { return e.err }

type existingReader struct {
	reader io.Reader
	err    error
}

func (r *existingReader) Read(buffer []byte) (int, error) {
	count, err := r.reader.Read(buffer)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return count, err
}

func warn(warning WarningFunc, message string) {
	if warning != nil {
		warning(message)
	}
}

func reusableFile(deviceRoot, relative, sourceRelative string, current catalog.Episode, signatures map[string]string, files DeviceFiles) (bool, error) {
	path, err := files.SafeDevicePath(deviceRoot, relative, false)
	if err != nil {
		return false, err
	}
	fileInfo, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fileInfo.Mode().IsRegular() || fileInfo.Size() == 0 {
		return false, nil
	}
	if signature, exists := signatures[relative]; exists {
		return signature == mediaSignature(current), nil
	}
	if relative != sourceRelative {
		return false, nil
	}
	if !isMP3(current, relative) && current.Enclosure.Length > 0 && fileInfo.Size() != current.Enclosure.Length {
		return false, nil
	}
	return true, nil
}
