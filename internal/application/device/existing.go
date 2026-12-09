package device

import (
	"context"
	"io"
	"os"
	"time"
)

const existingReadAttempts = 3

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
