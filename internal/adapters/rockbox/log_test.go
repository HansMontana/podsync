package rockbox

import (
	"fmt"
	"io"
	"strings"
	"testing"
)

type streamingLogReader struct {
	prefix    *strings.Reader
	remaining int64
	read      int64
}

func (r *streamingLogReader) Read(buffer []byte) (int, error) {
	if r.prefix.Len() > 0 {
		return r.prefix.Read(buffer)
	}
	if r.remaining == 0 {
		return 0, io.EOF
	}
	count := int64(len(buffer))
	if count > r.remaining {
		count = r.remaining
	}
	for index := int64(0); index < count; index++ {
		buffer[index] = 'x'
	}
	r.remaining -= count
	r.read += count
	return int(count), nil
}

func TestParseLogRetainsPartialPlaybackAsSkipped(t *testing.T) {
	records, err := ParseLog(strings.NewReader("100:20:100:/Podcasts/news/episode.mp3\n200:100:100:/Podcasts/news/episode.mp3\n"))
	if err != nil {
		t.Fatalf("ParseLog() returned error: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	record := records[0]
	if !record.Known || !record.LogKnown || !record.LogCompleted || record.PlayCount != 1 || !record.Skipped {
		t.Fatalf("got record %+v", record)
	}
}

func TestParseLogIgnoresZeroElapsedPlayback(t *testing.T) {
	records, err := ParseLog(strings.NewReader("100:0:100:/Podcasts/news/episode.mp3\n"))
	if err != nil {
		t.Fatalf("ParseLog() returned error: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("got records %+v", records)
	}
}

func TestParseLogRejectsTooManyRecords(t *testing.T) {
	var log strings.Builder
	for i := 0; i <= maxLogRecords; i++ {
		fmt.Fprintf(&log, "%d:100:100:/Podcasts/news/episode-%d.mp3\n", i+1, i)
	}
	if _, err := ParseLog(strings.NewReader(log.String())); err == nil {
		t.Fatal("ParseLog() accepted too many records")
	}
}

func TestParseLogEnforcesTotalSizeOnUnterminatedOverlongFinalLine(t *testing.T) {
	prefix := "1700000000:9000:10000:/Podcasts/podcast/episode.mp3\n"
	for _, size := range []int64{maxLogSize - 1, maxLogSize, maxLogSize + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			reader := &streamingLogReader{
				prefix:    strings.NewReader(prefix),
				remaining: size - int64(len(prefix)),
			}
			records, err := ParseLog(reader)
			if size > maxLogSize {
				if err == nil || !strings.Contains(err.Error(), "exceeds") {
					t.Fatalf("ParseLog() error = %v, want size-limit error", err)
				}
				if records != nil {
					t.Fatalf("ParseLog() returned partial records after size error: %+v", records)
				}
			} else if err != nil {
				t.Fatalf("ParseLog() returned error at valid size %d: %v", size, err)
			} else if len(records) != 1 || records[0].PlayCount != 1 {
				t.Fatalf("ParseLog() records = %+v, want valid preceding record", records)
			}
			if got := int64(len(prefix)) + reader.read; got > maxLogSize+1 {
				t.Fatalf("underlying reader consumed %d bytes, cap is %d", got, maxLogSize+1)
			}
		})
	}
}
