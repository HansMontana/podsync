package devicefs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	copyProgressByteThreshold   = 256 << 10
	copyProgressTimeThreshold   = 200 * time.Millisecond
	copyProgressMinimumInterval = 75 * time.Millisecond
)

func copyFileWithProgress(ctx context.Context, root string, copy FileCopy, verifyDevice func() error, completed, total int, progress FileProgressFunc) (int64, int64, error) {
	input, err := os.Open(copy.Source)
	if err != nil {
		return 0, 0, fmt.Errorf("open copy source %q: %w", copy.Source, err)
	}
	defer input.Close()
	var totalBytes int64
	if progress != nil {
		info, statErr := input.Stat()
		if statErr == nil && info.Mode().IsRegular() {
			totalBytes = info.Size()
		}
		progress(FileProgress{Phase: "copy", Started: true, Completed: completed, Total: total, Relative: copy.Relative, TotalBytes: totalBytes})
	}
	var reportBytes func(int64)
	if progress != nil {
		reportBytes = func(bytes int64) {
			progress(FileProgress{Phase: "copy", Completed: completed, Total: total, Relative: copy.Relative, Bytes: bytes, TotalBytes: totalBytes})
		}
	}
	bytesCopied, err := writeFromReaderProgress(ctx, root, copy.Relative, input, verifyDevice, reportBytes)
	return bytesCopied, totalBytes, err
}

func writeFile(ctx context.Context, root, relative string, content []byte, verifyDevice func() error) error {
	_, err := writeFromReaderProgress(ctx, root, relative, bytes.NewReader(content), verifyDevice, nil)
	return err
}

func writeFromReaderProgress(ctx context.Context, root, relative string, reader io.Reader, verifyDevice func() error, report func(int64)) (int64, error) {
	destination, err := SafeDevicePath(root, relative, true)
	if err != nil {
		return 0, fmt.Errorf("resolve destination: %w", err)
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	default:
	}
	temporary, err := os.CreateTemp(filepath.Dir(destination), ".podsync-*")
	if err != nil {
		return 0, fmt.Errorf("create temporary destination: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)

	var target io.Writer = temporary
	var writer *copyProgressWriter
	if report != nil {
		writer = &copyProgressWriter{writer: temporary, report: report, lastReportAt: time.Now()}
		target = writer
	}
	bytesCopied, copyErr := io.Copy(target, contextReader{ctx: ctx, reader: reader})
	if writer != nil {
		writer.Flush()
	}
	if copyErr != nil {
		_ = temporary.Close()
		return bytesCopied, fmt.Errorf("write temporary destination: %w", copyErr)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return bytesCopied, fmt.Errorf("sync temporary destination: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return bytesCopied, fmt.Errorf("close temporary destination: %w", err)
	}
	if verifyDevice != nil {
		if err := verifyDevice(); err != nil {
			return bytesCopied, fmt.Errorf("verify device before installing %q: %w", relative, err)
		}
	}
	if err := os.Rename(temporaryPath, destination); err != nil {
		return bytesCopied, fmt.Errorf("install %q: %w", relative, err)
	}
	if err := syncDirectory(filepath.Dir(destination)); err != nil {
		return bytesCopied, fmt.Errorf("sync destination directory: %w", err)
	}
	return bytesCopied, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (reader contextReader) Read(buffer []byte) (int, error) {
	select {
	case <-reader.ctx.Done():
		return 0, reader.ctx.Err()
	default:
		return reader.reader.Read(buffer)
	}
}

type copyProgressWriter struct {
	writer       io.Writer
	report       func(int64)
	bytes        int64
	lastReported int64
	lastReportAt time.Time
}

func (writer *copyProgressWriter) Write(buffer []byte) (int, error) {
	count, err := writer.writer.Write(buffer)
	writer.bytes += int64(count)
	if count > 0 {
		elapsed := time.Since(writer.lastReportAt)
		if elapsed >= copyProgressTimeThreshold || writer.bytes-writer.lastReported >= copyProgressByteThreshold && elapsed >= copyProgressMinimumInterval {
			writer.Flush()
		}
	}
	return count, err
}

func (writer *copyProgressWriter) Flush() {
	if writer.bytes == writer.lastReported {
		return
	}
	writer.report(writer.bytes)
	writer.lastReported = writer.bytes
	writer.lastReportAt = time.Now()
}
