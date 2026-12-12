package logging

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const retainedInvocationLogs = 10

func acquireDirectoryLock(directory string) (*os.File, error) {
	path := filepath.Join(directory, ".retention.lock")
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func releaseLock(file *os.File) {
	if file == nil {
		return
	}
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
	_ = file.Close()
}

func withDirectoryLock(directory string, action func() error) error {
	lock, err := acquireDirectoryLock(directory)
	if err != nil {
		return err
	}
	defer releaseLock(lock)
	return action()
}

type retainedLog struct {
	name string
	time time.Time
}

func pruneInvocationLogs(directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	var logs []retainedLog
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		stamp, ok := invocationLogTime(entry.Name())
		if !ok {
			continue
		}
		info, err := os.Lstat(filepath.Join(directory, entry.Name()))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		logs = append(logs, retainedLog{name: entry.Name(), time: stamp})
	}
	sort.Slice(logs, func(i, j int) bool {
		if logs[i].time.Equal(logs[j].time) {
			return logs[i].name > logs[j].name
		}
		return logs[i].time.After(logs[j].time)
	})
	for _, candidate := range logs[min(retainedInvocationLogs, len(logs)):] {
		path := filepath.Join(directory, candidate.name)
		fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("open old invocation log %q: %w", candidate.name, err)
		}
		file := os.NewFile(uintptr(fd), path)
		if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
			_ = file.Close()
			if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
				continue
			}
			return fmt.Errorf("lock old invocation log %q: %w", candidate.name, err)
		}
		removeErr := os.Remove(path)
		releaseLock(file)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return fmt.Errorf("remove old invocation log %q: %w", candidate.name, removeErr)
		}
	}
	return nil
}

func invocationLogTime(name string) (time.Time, bool) {
	if !strings.HasSuffix(name, ".log") {
		return time.Time{}, false
	}
	parts := strings.SplitN(name, "_", 4)
	if len(parts) != 4 {
		return time.Time{}, false
	}
	stamp := parts[0] + "_" + parts[1]
	parsed, err := time.Parse("2006-01-02_150405.000000000Z", stamp)
	if err != nil {
		return time.Time{}, false
	}
	if safeCommandName(parts[2]) != parts[2] {
		return time.Time{}, false
	}
	random := strings.TrimSuffix(parts[3], ".log")
	if len(random) < 8 {
		return time.Time{}, false
	}
	for _, value := range random {
		if !(value >= 'a' && value <= 'z') && !(value >= 'A' && value <= 'Z') && !(value >= '0' && value <= '9') {
			return time.Time{}, false
		}
	}
	return parsed, true
}
