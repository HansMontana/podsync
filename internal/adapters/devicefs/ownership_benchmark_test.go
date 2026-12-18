package devicefs

import (
	"fmt"
	"os"
	"testing"
)

// BenchmarkOwnershipCheckpoint1200 estimates manifest and signature rewrites
// for a 1,200-episode initial sync, comparing per-file and bounded-group state
// persistence.
func BenchmarkOwnershipCheckpoint1200(b *testing.B) {
	for _, checkpointSize := range []int{1, 8, 16, 32} {
		name := fmt.Sprintf("group-%d", checkpointSize)
		if checkpointSize == 1 {
			name = "per-file-state"
		}
		b.Run(name, func(b *testing.B) {
			layout := Layout{Root: b.TempDir()}
			paths := make([]string, 1200)
			for i := range paths {
				paths[i] = fmt.Sprintf("Podcasts/feed-1/Episode %04d.mp3", i)
			}
			var writtenBytes, stateWrites int64
			b.ReportAllocs()
			b.ReportMetric(float64((len(paths)+checkpointSize-1)/checkpointSize), "checkpoints/op")
			b.ResetTimer()
			for iteration := 0; iteration < b.N; iteration++ {
				managed := make([]string, 0, len(paths))
				signatures := make(map[string]string, len(paths))
				for start := 0; start < len(paths); start += checkpointSize {
					end := start + checkpointSize
					if end > len(paths) {
						end = len(paths)
					}
					managed = append(managed, paths[start:end]...)
					for _, relative := range paths[start:end] {
						signatures[relative] = fmt.Sprintf("%064x", len(signatures)+1)
					}
					if err := layout.SaveCommittedManagedPaths(managed); err != nil {
						b.Fatal(err)
					}
					writtenBytes += benchmarkFileSize(b, layout.ManifestPath())
					stateWrites++
					if err := layout.SaveMediaSignatures(signatures); err != nil {
						b.Fatal(err)
					}
					writtenBytes += benchmarkFileSize(b, layout.MediaSignaturesPath())
					stateWrites++
				}
			}
			b.ReportMetric(float64(writtenBytes)/float64(b.N), "rewritten-bytes/op")
			b.ReportMetric(float64(stateWrites)/float64(b.N), "state-writes/op")
			b.ReportMetric(float64(stateWrites*2)/float64(b.N), "sync-attempts/op")
		})
	}
}

func benchmarkFileSize(b *testing.B, path string) int64 {
	b.Helper()
	b.StopTimer()
	info, err := os.Stat(path)
	b.StartTimer()
	if err != nil {
		b.Fatal(err)
	}
	return info.Size()
}
