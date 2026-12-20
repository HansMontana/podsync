package logging

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// OutputMode selects where an invocation's diagnostic log is written.
type OutputMode uint8

const (
	// OutputMirror writes diagnostics to both the persistent log and console.
	OutputMirror OutputMode = iota
	// OutputFileOnly keeps diagnostics out of the console while a renderer owns it.
	OutputFileOnly
	// OutputQuiet suppresses console diagnostics while retaining persistent logs.
	OutputQuiet
)

// InvocationOptions configures a host-side per-command diagnostic log.
type InvocationOptions struct {
	Directory   string
	Command     string
	Version     string
	DeviceRoots []string
	Console     io.Writer
	Mode        OutputMode
	StartedAt   time.Time
	Now         func() time.Time
}

// InvocationLog owns the file and logger for one CLI invocation.
type InvocationLog struct {
	directory             string
	path                  string
	file                  *os.File
	writer                *invocationWriter
	logger                *Logger
	initialRetentionError string
}

type invocationWriter struct {
	mu          sync.Mutex
	file        *os.File
	console     io.Writer
	mode        OutputMode
	fileError   error
	fileFailed  chan struct{}
	failedOnce  sync.Once
	warningOnce sync.Once
}

// LogDirectory returns the conventional per-user podsync log directory.
func LogDirectory(goos, home, xdgStateHome string) (string, error) {
	if home == "" {
		return "", fmt.Errorf("home directory is unavailable")
	}
	switch goos {
	case "linux":
		if filepath.IsAbs(xdgStateHome) {
			return filepath.Join(xdgStateHome, "podsync", "logs"), nil
		}
		return filepath.Join(home, ".local", "state", "podsync", "logs"), nil
	case "darwin":
		return filepath.Join(home, "Library", "Logs", "podsync"), nil
	default:
		return "", fmt.Errorf("persistent invocation logs are unsupported on %s", goos)
	}
}

// OpenInvocationLog creates a unique, private, append-only log. Device roots
// are checked before any directory or log file is created.
func OpenInvocationLog(options InvocationOptions) (*InvocationLog, error) {
	if options.Directory == "" {
		return nil, fmt.Errorf("invocation log directory is empty")
	}
	if options.Console == nil {
		options.Console = io.Discard
	}
	if options.Now == nil {
		options.Now = time.Now
	}

	directory, existingParent, err := canonicalProspectivePath(options.Directory)
	if err != nil {
		return nil, fmt.Errorf("resolve invocation log directory: %w", err)
	}
	if err := rejectDeviceLogPath(directory, existingParent, options.DeviceRoots); err != nil {
		return nil, fmt.Errorf("unsafe invocation log directory: %w", err)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create invocation log directory: %w", err)
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return nil, fmt.Errorf("inspect invocation log directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("invocation log directory is not a real directory")
	}
	var directoryStat unix.Stat_t
	if err := unix.Stat(directory, &directoryStat); err != nil {
		return nil, fmt.Errorf("inspect invocation log owner: %w", err)
	}
	if int(directoryStat.Uid) != unix.Geteuid() {
		return nil, fmt.Errorf("invocation log directory is not owned by the current user")
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		return nil, fmt.Errorf("protect invocation log directory: %w", err)
	}
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, fmt.Errorf("canonicalize invocation log directory: %w", err)
	}
	existingParent, err = nearestExistingPath(directory)
	if err != nil {
		return nil, fmt.Errorf("inspect invocation log directory: %w", err)
	}
	if err := rejectDeviceLogPath(directory, existingParent, options.DeviceRoots); err != nil {
		return nil, fmt.Errorf("unsafe invocation log directory: %w", err)
	}

	directoryLock, err := acquireDirectoryLock(directory)
	if err != nil {
		return nil, fmt.Errorf("lock invocation log directory: %w", err)
	}
	defer releaseLock(directoryLock)

	startedAt := options.StartedAt
	if startedAt.IsZero() {
		startedAt = options.Now()
	}
	command := safeCommandName(options.Command)
	stamp := startedAt.UTC().Format("2006-01-02_150405.000000000Z")
	file, err := os.CreateTemp(directory, stamp+"_"+command+"_*.log")
	if err != nil {
		return nil, fmt.Errorf("create invocation log: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return nil, fmt.Errorf("protect invocation log: %w", err)
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return nil, fmt.Errorf("lock invocation log: %w", err)
	}

	writer := &invocationWriter{
		file:       file,
		console:    options.Console,
		mode:       options.Mode,
		fileFailed: make(chan struct{}),
	}
	invocation := &InvocationLog{
		directory: directory,
		path:      file.Name(),
		file:      file,
		writer:    writer,
		logger:    New(writer),
	}
	if err := pruneInvocationLogs(directory); err != nil {
		invocation.initialRetentionError = err.Error()
		invocation.logger.WithComponent("logging").Warn("Could not apply invocation log retention: " + err.Error())
	}
	invocation.logger.WithComponent("cli").Info(fmt.Sprintf("Starting podsync %s command %s; invocation started %s", options.Version, command, startedAt.Format(time.RFC3339Nano)))
	return invocation, nil
}

func (invocation *InvocationLog) Logger() *Logger {
	return invocation.logger
}

func (invocation *InvocationLog) Path() string {
	return invocation.path
}

func (invocation *InvocationLog) FileFailure() <-chan struct{} {
	return invocation.writer.fileFailed
}

func (invocation *InvocationLog) FileError() error {
	invocation.writer.mu.Lock()
	defer invocation.writer.mu.Unlock()
	return invocation.writer.fileError
}

func (invocation *InvocationLog) SetOutputMode(mode OutputMode) {
	invocation.writer.mu.Lock()
	invocation.writer.mode = mode
	invocation.writer.mu.Unlock()
}

func (invocation *InvocationLog) OutputMode() OutputMode {
	invocation.writer.mu.Lock()
	defer invocation.writer.mu.Unlock()
	return invocation.writer.mode
}

// FileFailureWarning returns the persistent sink failure warning once when
// console diagnostics are enabled.
func (invocation *InvocationLog) FileFailureWarning() string {
	invocation.writer.mu.Lock()
	defer invocation.writer.mu.Unlock()
	if invocation.writer.fileError == nil || invocation.writer.mode == OutputQuiet {
		return ""
	}
	var warning string
	invocation.writer.warningOnce.Do(func() {
		warning = SanitizeTerminalText("podsync: warning: persistent invocation log write failed: " + invocation.writer.fileError.Error() + "\n")
	})
	return warning
}

// Finish records the command outcome and duration, closes the file, and retries
// retention. It must run before the process calls os.Exit.
func (invocation *InvocationLog) Finish(outcome string, duration time.Duration) error {
	if outcome != "" {
		invocation.logger.WithComponent("cli").Info("Command outcome: " + outcome)
	}
	invocation.logger.WithComponent("cli").Info(fmt.Sprintf("Command duration: %s", duration.Round(time.Millisecond)))

	invocation.writer.mu.Lock()
	file := invocation.file
	invocation.file = nil
	invocation.writer.file = nil
	var fileErr error
	if invocation.writer.fileError != nil {
		fileErr = fmt.Errorf("write invocation log: %w", invocation.writer.fileError)
	}
	if file != nil {
		if err := file.Sync(); err != nil {
			fileErr = fmt.Errorf("sync invocation log: %w", err)
		}
		if err := unix.Flock(int(file.Fd()), unix.LOCK_UN); err != nil {
			fileErr = errors.Join(fileErr, fmt.Errorf("unlock invocation log: %w", err))
		}
		if err := file.Close(); err != nil {
			fileErr = errors.Join(fileErr, fmt.Errorf("close invocation log: %w", err))
		}
	}
	invocation.writer.mu.Unlock()

	if err := withDirectoryLock(invocation.directory, func() error {
		return pruneInvocationLogs(invocation.directory)
	}); err != nil && err.Error() != invocation.initialRetentionError {
		fileErr = errors.Join(fileErr, fmt.Errorf("retain invocation logs: %w", err))
	}
	return fileErr
}

func (writer *invocationWriter) Write(data []byte) (int, error) {
	writer.mu.Lock()
	mode := writer.mode
	var fileError error
	if writer.file != nil && writer.fileError == nil {
		n, err := writer.file.Write(data)
		if err == nil && n != len(data) {
			err = io.ErrShortWrite
		}
		if err != nil {
			writer.fileError = err
			fileError = err
			writer.failedOnce.Do(func() { close(writer.fileFailed) })
		}
	}
	if writer.fileError != nil {
		fileError = writer.fileError
	}
	writer.mu.Unlock()

	if mode == OutputMirror {
		_, _ = writer.console.Write(data)
		if fileError != nil {
			writer.warningOnce.Do(func() {
				message := SanitizeTerminalText("podsync: warning: persistent invocation log write failed: " + fileError.Error() + "\n")
				_, _ = io.WriteString(writer.console, message)
			})
		}
	}
	// The application must keep running if a diagnostic sink fails.
	return len(data), nil
}

func safeCommandName(command string) string {
	if command == "" {
		return "help"
	}
	for _, value := range command {
		if !(value >= 'a' && value <= 'z') && !(value >= 'A' && value <= 'Z') && !(value >= '0' && value <= '9') && value != '-' {
			return "unknown"
		}
	}
	return command
}

func canonicalProspectivePath(path string) (string, string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	canonical, existing, err := canonicalWithMissingTail(absolute)
	if err != nil {
		return "", "", err
	}
	return canonical, existing, nil
}

func canonicalWithMissingTail(path string) (string, string, error) {
	var missing []string
	cursor := filepath.Clean(path)
	for {
		info, err := os.Lstat(cursor)
		if err == nil {
			if len(missing) == 0 && info.Mode()&os.ModeSymlink != 0 {
				return "", "", fmt.Errorf("path is a symlink")
			}
			resolved, err := filepath.EvalSymlinks(cursor)
			if err != nil {
				return "", "", err
			}
			for index := len(missing) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, missing[index])
			}
			return filepath.Clean(resolved), cursor, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", "", err
		}
		parent := filepath.Dir(cursor)
		if parent == cursor {
			return "", "", err
		}
		missing = append(missing, filepath.Base(cursor))
		cursor = parent
	}
}

func nearestExistingPath(path string) (string, error) {
	cursor := filepath.Clean(path)
	for {
		_, err := os.Lstat(cursor)
		if err == nil {
			return cursor, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cursor)
		if parent == cursor {
			return "", err
		}
		cursor = parent
	}
}

func rejectDeviceLogPath(directory, existingParent string, roots []string) error {
	for _, root := range roots {
		if root == "" {
			continue
		}
		absoluteRoot, err := filepath.Abs(root)
		if err != nil {
			return fmt.Errorf("resolve device root %q: %w", root, err)
		}
		resolvedRoot, err := filepath.EvalSymlinks(absoluteRoot)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("resolve device root %q: %w", root, err)
		}
		if pathWithin(resolvedRoot, directory) {
			return fmt.Errorf("log directory is inside device root %q", resolvedRoot)
		}
		rootDevice, rootErr := filesystemDevice(resolvedRoot)
		logDevice, logErr := filesystemDevice(existingParent)
		if rootErr == nil && logErr == nil && rootDevice == logDevice && isMountPoint(resolvedRoot) {
			return fmt.Errorf("log directory is on the device filesystem mounted at %q", resolvedRoot)
		}
	}
	if mountedDeviceAncestor(directory) {
		return fmt.Errorf("log directory is inside a mounted podsync device")
	}
	return nil
}

func pathWithin(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	return err == nil && (relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))))
}

func filesystemDevice(path string) (uint64, error) {
	var info unix.Stat_t
	if err := unix.Stat(path, &info); err != nil {
		return 0, err
	}
	return uint64(info.Dev), nil
}

func isMountPoint(path string) bool {
	parent := filepath.Dir(path)
	if parent == path {
		return true
	}
	device, err := filesystemDevice(path)
	if err != nil {
		return false
	}
	parentDevice, err := filesystemDevice(parent)
	return err == nil && device != parentDevice
}

func mountedDeviceAncestor(path string) bool {
	for current := filepath.Clean(path); ; current = filepath.Dir(current) {
		database := filepath.Join(current, "Podsync", "podsync.db")
		if info, err := os.Stat(database); err == nil && info.Mode().IsRegular() && isMountPoint(current) {
			return true
		}
		if isStandardMountedVolume(current) {
			return true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
	}
}

func isStandardMountedVolume(path string) bool {
	if !isMountPoint(path) {
		return false
	}
	parent := filepath.Dir(path)
	switch runtime.GOOS {
	case "linux":
		currentUser, err := user.Current()
		if err != nil {
			return false
		}
		return parent == filepath.Join("/media", currentUser.Username) || parent == filepath.Join("/run/media", currentUser.Username)
	case "darwin":
		return parent == "/Volumes"
	default:
		return false
	}
}
