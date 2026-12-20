package download

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

func TestEpisodeReportsBytesReadBeforeHeaderAndPrefixFailures(t *testing.T) {
	readFailure := errors.New("synthetic response read failure")
	tests := []struct {
		name    string
		body    *testResponseBody
		wantErr error
		want    int64
	}{
		{
			name: "rejected media signature",
			body: &testResponseBody{data: bytes.Repeat([]byte{
				0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2',
			}, 100), err: io.EOF},
			wantErr: ErrUnsupportedMedia,
			want:    512,
		},
		{
			name:    "early response read error",
			body:    &testResponseBody{data: []byte("audio prefix"), err: readFailure},
			wantErr: readFailure,
			want:    int64(len("audio prefix")),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var updates []Progress
			_, _, err := EpisodeWithVideoCandidateProgress(
				context.Background(), clientWithTestResponseBody(test.body),
				catalog.Episode{Enclosure: catalog.Enclosure{URL: "https://example.com/episode", Type: "audio/ogg"}},
				t.TempDir(), DefaultMaxEpisodeDownloadSize, false,
				func(update Progress) { updates = append(updates, update) },
			)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("download error = %v, want %v", err, test.wantErr)
			}
			if len(updates) != 1 || updates[0].Bytes != test.want || updates[0].TotalBytes != 0 {
				t.Fatalf("measured prefix progress = %+v, want one report of %d bytes with unknown total", updates, test.want)
			}
		})
	}
}
