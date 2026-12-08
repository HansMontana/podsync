package devicefs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// BenchmarkApplyFilePlanRepeatedPlaylists measures replaying an unchanged
// 50-playlist plan; SetBytes reports planned content, not actual writes.
func BenchmarkApplyFilePlanRepeatedPlaylists(b *testing.B) {
	root := b.TempDir()
	var content strings.Builder
	content.WriteString("#EXTM3U\n")
	for i := 0; i < 64; i++ {
		fmt.Fprintf(&content, "#EXTINF:180,Episode %d\n../Podcasts/feed/Episode %d.mp3\n", i, i)
	}
	playlistContent := []byte(content.String())
	plan := FilePlan{}
	var manifest strings.Builder
	var bytesPerPlan int64
	for i := 0; i < 50; i++ {
		relative := fmt.Sprintf("Playlists/Feed %02d.m3u8", i)
		plan.Playlists = append(plan.Playlists, PlaylistFile{Relative: relative, Content: playlistContent})
		manifest.WriteString(relative)
		manifest.WriteByte('\n')
		bytesPerPlan += int64(len(playlistContent))
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(fullPath, playlistContent, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	manifestContent := []byte(manifest.String())
	plan.Playlists = append(plan.Playlists, PlaylistFile{Relative: "Podsync/managed-files.txt", Content: manifestContent})
	fullManifestPath := filepath.Join(root, "Podsync", "managed-files.txt")
	if err := os.MkdirAll(filepath.Dir(fullManifestPath), 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(fullManifestPath, manifestContent, 0o644); err != nil {
		b.Fatal(err)
	}

	b.SetBytes(bytesPerPlan + int64(len(manifestContent)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ApplyFilePlan(context.Background(), root, plan); err != nil {
			b.Fatal(err)
		}
	}
}
