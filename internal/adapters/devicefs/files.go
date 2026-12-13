package devicefs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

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

type FilePlan struct {
	Copies       []FileCopy
	Playlists    []PlaylistFile
	Keep         []string
	Deletes      []string
	VerifyDevice func() error
}

// VerifyManagedFiles checks that every manifest entry is a valid, non-empty
// regular file without changing the device.
func VerifyManagedFiles(deviceRoot string, managed []string) error {
	return VerifyManagedFilesWithProgressContext(context.Background(), deviceRoot, managed, nil)
}

func VerifyManagedFilesWithProgress(deviceRoot string, managed []string, progress FileProgressFunc) error {
	return VerifyManagedFilesWithProgressContext(context.Background(), deviceRoot, managed, progress)
}

func VerifyManagedFilesWithProgressContext(ctx context.Context, deviceRoot string, managed []string, progress FileProgressFunc) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := BuildFilePlan(managed, nil, nil, nil); err != nil {
		return fmt.Errorf("validate managed paths: %w", err)
	}
	if progress != nil && len(managed) > 0 {
		progress(FileProgress{Phase: "verify", Total: len(managed)})
	}
	for index, relative := range managed {
		if err := ctx.Err(); err != nil {
			if progress != nil {
				progress(FileProgress{Phase: "verify", Completed: index, Total: len(managed), Relative: relative, Err: err})
			}
			return err
		}
		path, err := SafeDevicePath(deviceRoot, relative, false)
		if err != nil {
			if progress != nil {
				progress(FileProgress{Phase: "verify", Completed: index, Total: len(managed), Relative: relative, Err: err})
			}
			return fmt.Errorf("resolve managed path %q: %w", relative, err)
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			err = fmt.Errorf("managed file is missing: %q", relative)
			if progress != nil {
				progress(FileProgress{Phase: "verify", Completed: index, Total: len(managed), Relative: relative, Err: err})
			}
			return err
		}
		if err != nil {
			if progress != nil {
				progress(FileProgress{Phase: "verify", Completed: index, Total: len(managed), Relative: relative, Err: err})
			}
			return fmt.Errorf("inspect managed file %q: %w", relative, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			err = fmt.Errorf("managed file is a symlink: %q", relative)
			if progress != nil {
				progress(FileProgress{Phase: "verify", Completed: index, Total: len(managed), Relative: relative, Err: err})
			}
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			err = fmt.Errorf("managed file is not a non-empty regular file: %q", relative)
			if progress != nil {
				progress(FileProgress{Phase: "verify", Completed: index, Total: len(managed), Relative: relative, Err: err})
			}
			return err
		}
		if progress != nil {
			progress(FileProgress{Phase: "verify", Completed: index + 1, Total: len(managed), Relative: relative})
		}
	}
	return nil
}

// BuildFilePlan limits every device operation to podsync-owned paths.
func BuildFilePlan(managed []string, copies []FileCopy, playlists []PlaylistFile, keep []string) (FilePlan, error) {
	plan := FilePlan{Copies: append([]FileCopy(nil), copies...), Playlists: append([]PlaylistFile(nil), playlists...), Keep: append([]string(nil), keep...)}
	desired := make(map[string]struct{}, len(copies)+len(playlists)+len(keep))
	for _, relative := range append(copyPaths(copies), append(playlistPaths(playlists), keep...)...) {
		if err := validateManagedPath(relative); err != nil {
			return FilePlan{}, err
		}
		if _, exists := desired[relative]; exists {
			return FilePlan{}, fmt.Errorf("duplicate desired path: %q", relative)
		}
		desired[relative] = struct{}{}
	}
	for _, relative := range managed {
		if err := validateManagedPath(relative); err != nil {
			return FilePlan{}, fmt.Errorf("managed path: %w", err)
		}
		if _, exists := desired[relative]; !exists {
			plan.Deletes = append(plan.Deletes, relative)
		}
	}
	return plan, nil
}

func copyPaths(copies []FileCopy) []string {
	paths := make([]string, len(copies))
	for i, copy := range copies {
		paths[i] = copy.Relative
	}
	return paths
}

func playlistPaths(playlists []PlaylistFile) []string {
	paths := make([]string, len(playlists))
	for i, playlist := range playlists {
		paths[i] = playlist.Relative
	}
	return paths
}

// ApplyFilePlan installs content, removes obsolete owned files, then commits
// the manifest last so failed deletion remains recoverable on a later sync.
func ApplyFilePlan(ctx context.Context, deviceRoot string, plan FilePlan) error {
	return ApplyFilePlanWithProgress(ctx, deviceRoot, plan, nil)
}

func ApplyFilePlanWithProgress(ctx context.Context, deviceRoot string, plan FilePlan, progress FileProgressFunc) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	copyTotal := len(plan.Copies)
	if progress != nil && copyTotal > 0 {
		progress(FileProgress{Phase: "copy", Total: copyTotal})
	}
	for i, copy := range plan.Copies {
		bytesCopied, totalBytes, err := copyFileWithProgress(ctx, deviceRoot, copy, plan.VerifyDevice, i, copyTotal, progress)
		if err != nil {
			if progress != nil {
				progress(FileProgress{Phase: "copy", Completed: i, Total: copyTotal, Relative: copy.Relative, Bytes: bytesCopied, TotalBytes: totalBytes, Err: err})
			}
			return err
		}
		if progress != nil {
			progress(FileProgress{Phase: "copy", Completed: i + 1, Total: copyTotal, Relative: copy.Relative, Bytes: bytesCopied, TotalBytes: totalBytes})
		}
	}
	var manifest *PlaylistFile
	playlistTotal := 0
	playlistCompleted := 0
	playlistWrites := make([]bool, len(plan.Playlists))
	for i, playlist := range plan.Playlists {
		if err := ctx.Err(); err != nil {
			return err
		}
		if playlist.Relative == "Podsync/managed-files.txt" {
			continue
		}
		unchanged, err := fileMatchesContent(deviceRoot, playlist.Relative, playlist.Content)
		if err != nil {
			return fmt.Errorf("compare playlist %q: %w", playlist.Relative, err)
		}
		playlistWrites[i] = !unchanged
		if playlistWrites[i] {
			playlistTotal++
		}
	}
	if progress != nil && playlistTotal > 0 {
		progress(FileProgress{Phase: "playlist", Total: playlistTotal})
	}
	for i := range plan.Playlists {
		if err := ctx.Err(); err != nil {
			return err
		}
		playlist := plan.Playlists[i]
		if playlist.Relative == "Podsync/managed-files.txt" {
			manifest = &playlist
			continue
		}
		if !playlistWrites[i] {
			continue
		}
		if progress != nil {
			progress(FileProgress{Phase: "playlist", Started: true, Completed: playlistCompleted, Total: playlistTotal, Relative: playlist.Relative})
		}
		if err := writeFile(ctx, deviceRoot, playlist.Relative, playlist.Content, plan.VerifyDevice); err != nil {
			if progress != nil {
				progress(FileProgress{Phase: "playlist", Completed: playlistCompleted, Total: playlistTotal, Relative: playlist.Relative, Err: err})
			}
			return err
		}
		playlistCompleted++
		if progress != nil {
			progress(FileProgress{Phase: "playlist", Completed: playlistCompleted, Total: playlistTotal, Relative: playlist.Relative})
		}
	}
	if progress != nil && len(plan.Deletes) > 0 {
		progress(FileProgress{Phase: "delete", Total: len(plan.Deletes)})
	}
	for i, relative := range plan.Deletes {
		select {
		case <-ctx.Done():
			err := ctx.Err()
			if progress != nil {
				progress(FileProgress{Phase: "delete", Completed: i, Total: len(plan.Deletes), Relative: relative, Err: err})
			}
			return err
		default:
		}
		if plan.VerifyDevice != nil {
			if err := plan.VerifyDevice(); err != nil {
				if progress != nil {
					progress(FileProgress{Phase: "delete", Completed: i, Total: len(plan.Deletes), Relative: relative, Err: err})
				}
				return fmt.Errorf("verify device before deleting %q: %w", relative, err)
			}
		}
		if progress != nil {
			progress(FileProgress{Phase: "delete", Started: true, Completed: i, Total: len(plan.Deletes), Relative: relative})
		}
		destination, err := SafeDevicePath(deviceRoot, relative, false)
		if err != nil {
			if progress != nil {
				progress(FileProgress{Phase: "delete", Completed: i, Total: len(plan.Deletes), Relative: relative, Err: err})
			}
			return fmt.Errorf("delete %q: %w", relative, err)
		}
		if err := os.Remove(destination); err != nil && !os.IsNotExist(err) {
			if progress != nil {
				progress(FileProgress{Phase: "delete", Completed: i, Total: len(plan.Deletes), Relative: relative, Err: err})
			}
			return fmt.Errorf("delete %q: %w", relative, err)
		}
		if progress != nil {
			progress(FileProgress{Phase: "delete", Completed: i + 1, Total: len(plan.Deletes), Relative: relative})
		}
	}
	if manifest != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		unchanged, err := fileMatchesContent(deviceRoot, manifest.Relative, manifest.Content)
		if err != nil {
			return fmt.Errorf("compare managed manifest: %w", err)
		}
		if !unchanged {
			if progress != nil {
				progress(FileProgress{Phase: "manifest", Started: true, Total: 1, Relative: manifest.Relative})
			}
			if err := writeFile(ctx, deviceRoot, manifest.Relative, manifest.Content, plan.VerifyDevice); err != nil {
				if progress != nil {
					progress(FileProgress{Phase: "manifest", Total: 1, Relative: manifest.Relative, Err: err})
				}
				return err
			}
			if progress != nil {
				progress(FileProgress{Phase: "manifest", Completed: 1, Total: 1, Relative: manifest.Relative})
			}
		} else if progress != nil {
			progress(FileProgress{Phase: "manifest", Completed: 1, Total: 1, Relative: manifest.Relative, Unchanged: true})
		}
	}
	return nil
}

func fileMatchesContent(root, relative string, content []byte) (bool, error) {
	destination, err := SafeDevicePath(root, relative, false)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(destination)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() != int64(len(content)) {
		return false, nil
	}
	file, err := os.Open(destination)
	if err != nil {
		return false, nil
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		return false, nil
	}
	existing, err := io.ReadAll(io.LimitReader(file, int64(len(content))+1))
	if err != nil || len(existing) != len(content) {
		return false, nil
	}
	return bytes.Equal(existing, content), nil
}

var playlistPathPattern = regexp.MustCompile(`^Playlists/.+\.m3u8$`)

func validateManagedPath(relative string) error {
	if relative == "" || filepath.IsAbs(relative) || strings.ContainsAny(relative, "\r\n\x00") {
		return fmt.Errorf("path must be a safe relative path: %q", relative)
	}
	clean := filepath.ToSlash(filepath.Clean(relative))
	if clean != relative || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("path escapes device root: %q", relative)
	}
	if clean == "Podsync/managed-files.txt" || validAudioPath(clean) || validPlaylistPath(clean) {
		return nil
	}
	return fmt.Errorf("path is outside podsync-managed locations: %q", relative)
}

func validAudioPath(value string) bool {
	parts := strings.Split(value, "/")
	if len(parts) != 3 || parts[0] != "Podcasts" || parts[1] == "" {
		return false
	}
	if isLegacyFeedDirectory(parts[1]) {
		return false
	}
	for _, character := range parts[1] {
		if unicode.IsLetter(character) || unicode.IsNumber(character) || strings.ContainsRune("._-", character) {
			continue
		}
		return false
	}
	name := parts[2]
	extension := filepath.Ext(name)
	if extension == "" || len(name) == len(extension) {
		return false
	}
	for _, character := range strings.TrimSuffix(name, extension) {
		if unicode.IsLetter(character) || unicode.IsNumber(character) || strings.ContainsRune(" .,_-'()&!", character) {
			continue
		}
		return false
	}
	return true
}

func isLegacyFeedDirectory(value string) bool {
	digits := strings.TrimPrefix(value, "feed-")
	if digits == value || digits == "" || digits[0] == '0' {
		return false
	}
	for _, character := range digits {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

// validPlaylistPath keeps playlist paths within one portable VFAT filename.
func validPlaylistPath(path string) bool {
	if !playlistPathPattern.MatchString(path) {
		return false
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, "Playlists/"), ".m3u8")
	// Avoid hidden playlist files on Unix hosts.
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	for _, character := range name {
		if unicode.IsControl(character) || strings.ContainsRune(`<>:"/\|?*`, character) {
			return false
		}
	}
	return true
}

// SafeDevicePath rejects symlinks in every existing path component. This is a
// portable best-effort guard for device filesystems that normally lack links.
func SafeDevicePath(root, relative string, createParents bool) (string, error) {
	if err := validateManagedPath(relative); err != nil {
		return "", err
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", fmt.Errorf("inspect device root: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("device root is not a real directory")
	}
	parts := strings.Split(relative, "/")
	directory := root
	for _, part := range parts[:len(parts)-1] {
		directory = filepath.Join(directory, part)
		info, err := os.Lstat(directory)
		if os.IsNotExist(err) {
			if !createParents {
				return filepath.Join(directory, parts[len(parts)-1]), nil
			}
			if err := os.Mkdir(directory, 0o755); err != nil {
				return "", err
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("path component %q is not a real directory", part)
		}
	}
	return filepath.Join(directory, parts[len(parts)-1]), nil
}
