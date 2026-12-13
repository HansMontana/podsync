package download

import (
	"io"
	"time"
)

const (
	progressByteThreshold   = 256 << 10
	progressTimeThreshold   = 200 * time.Millisecond
	progressMinimumInterval = 75 * time.Millisecond
)

type Progress struct {
	Bytes      int64
	TotalBytes int64
}

type ProgressReporter func(Progress)

type progressReader struct {
	reader     io.Reader
	bytes      int64
	totalBytes int64
	reporter   ProgressReporter
	lastBytes  int64
	lastReport time.Time
}

func newProgressReader(reader io.Reader, initialBytes, totalBytes int64, reporter ProgressReporter) *progressReader {
	progress := &progressReader{
		reader:     reader,
		bytes:      initialBytes,
		totalBytes: totalBytes,
		reporter:   reporter,
		lastBytes:  -1,
		lastReport: time.Now(),
	}
	progress.report()
	return progress
}

func (progress *progressReader) Read(buffer []byte) (int, error) {
	count, err := progress.reader.Read(buffer)
	if count > 0 {
		progress.bytes += int64(count)
		elapsed := time.Since(progress.lastReport)
		if elapsed >= progressTimeThreshold || progress.bytes-progress.lastBytes >= progressByteThreshold && elapsed >= progressMinimumInterval {
			progress.report()
		}
	}
	return count, err
}

func (progress *progressReader) Flush() {
	progress.report()
}

func (progress *progressReader) report() {
	if progress.reporter == nil || progress.bytes == progress.lastBytes && !progress.lastReport.IsZero() {
		return
	}
	progress.reporter(Progress{Bytes: progress.bytes, TotalBytes: progress.totalBytes})
	progress.lastBytes = progress.bytes
	progress.lastReport = time.Now()
}
