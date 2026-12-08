package rockbox

import (
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseTagCacheRockboxGeneratedFixture(t *testing.T) {
	fixtureDirectory := filepath.Join("testdata", "rockbox-19c2d176-ipodmini2g")
	databaseDirectory := t.TempDir()
	for _, name := range []string{"database_idx.tcd", "database_4.tcd"} {
		encoded, err := os.ReadFile(filepath.Join(fixtureDirectory, name+".b64"))
		if err != nil {
			t.Fatal(err)
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
		if err != nil {
			t.Fatalf("decode Rockbox fixture %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(databaseDirectory, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	records, err := ParseTagCache(databaseDirectory)
	if err != nil {
		t.Fatalf("ParseTagCache() rejected Rockbox-generated fixture: %v", err)
	}
	if len(records) != 1 || records[0].Path != "/Podcasts/fixture/episode.mp3" ||
		!records[0].Known || records[0].PlayCount != 0 || !records[0].LastPlayed.IsZero() {
		t.Fatalf("Rockbox-generated TagCache records = %+v", records)
	}
}

func TestParseTagCacheLittleEndian(t *testing.T) {
	directory := writeTagCacheFixture(t, binary.LittleEndian, false)
	records, err := ParseTagCache(directory)
	if err != nil {
		t.Fatalf("ParseTagCache() returned error: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("got records %+v", records)
	}
	if records[0].Path != "/Podcasts/podcast/episode.mp3" || records[0].PlayCount != 4 || !records[0].LastPlayed.IsZero() {
		t.Fatalf("got record %+v", records[0])
	}
}

func TestParseTagCacheBigEndian(t *testing.T) {
	directory := writeTagCacheFixture(t, binary.BigEndian, false)
	records, err := ParseTagCache(directory)
	if err != nil {
		t.Fatalf("ParseTagCache() returned error: %v", err)
	}
	if len(records) != 1 || records[0].PlayCount != 4 {
		t.Fatalf("got records %+v", records)
	}
}

func TestParseTagCacheSkipsDeletedEntries(t *testing.T) {
	directory := writeTagCacheFixture(t, binary.LittleEndian, true)
	records, err := ParseTagCache(directory)
	if err != nil {
		t.Fatalf("ParseTagCache() returned error: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("got deleted records %+v", records)
	}
}

func TestParseTagCacheRejectsDirtyMaster(t *testing.T) {
	directory := writeTagCacheFixture(t, binary.LittleEndian, false)
	path := filepath.Join(directory, "database_idx.tcd")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint32(data[20:24], 1)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTagCache(directory); err == nil {
		t.Fatal("ParseTagCache() accepted a dirty master")
	}
}

func TestParseTagCacheRejectsMalformedFixtureFields(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		truncate int
		edit     func([]byte)
	}{
		{
			name: "master magic",
			file: "database_idx.tcd",
			edit: func(data []byte) { binary.LittleEndian.PutUint32(data[:4], 0) },
		},
		{
			name: "filename entry count mismatch",
			file: "database_4.tcd",
			edit: func(data []byte) { binary.LittleEndian.PutUint32(data[8:12], 2) },
		},
		{
			name: "filename index out of range",
			file: "database_4.tcd",
			edit: func(data []byte) { binary.LittleEndian.PutUint32(data[16:20], 1) },
		},
		{
			name: "filename missing terminator",
			file: "database_4.tcd",
			edit: func(data []byte) {
				for i := 20; i < len(data); i++ {
					data[i] = 'x'
				}
			},
		},
		{
			name: "negative play count",
			file: "database_idx.tcd",
			edit: func(data []byte) {
				binary.LittleEndian.PutUint32(data[tagCacheMasterHeader+tagPlayCount*4:], ^uint32(0))
			},
		},
		{
			name:     "truncated master entry",
			file:     "database_idx.tcd",
			truncate: 1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := writeTagCacheFixture(t, binary.LittleEndian, false)
			path := filepath.Join(directory, test.file)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if test.truncate > 0 {
				data = data[:len(data)-test.truncate]
			} else {
				test.edit(data)
			}
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := ParseTagCache(directory); err == nil {
				t.Fatal("ParseTagCache() accepted malformed TagCache data")
			}
		})
	}
}

func writeTagCacheFixture(t *testing.T, order binary.ByteOrder, deleted bool) string {
	t.Helper()
	directory := t.TempDir()
	entrySize := tagCacheTagCount*4 + 4
	master := make([]byte, tagCacheMasterHeader+entrySize)
	order.PutUint32(master[0:4], tagCacheMagic)
	order.PutUint32(master[4:8], uint32(entrySize))
	order.PutUint32(master[8:12], 1)
	base := tagCacheMasterHeader
	order.PutUint32(master[base+tagPlayCount*4:], 4)
	order.PutUint32(master[base+tagLastPlayed*4:], 1700000000)
	if deleted {
		order.PutUint32(master[base+tagCacheTagCount*4:], tagCacheDeleted)
	}
	if err := os.WriteFile(filepath.Join(directory, "database_idx.tcd"), master, 0o644); err != nil {
		t.Fatal(err)
	}

	// Rockbox aligns values and may leave padding after the terminating NUL.
	data := append([]byte("/Podcasts/podcast/episode.mp3\x00"), 0, 0, 0)
	filename := make([]byte, 12+8+len(data))
	order.PutUint32(filename[0:4], tagCacheMagic)
	order.PutUint32(filename[4:8], uint32(len(filename)-12))
	order.PutUint32(filename[8:12], 1)
	order.PutUint32(filename[12:16], uint32(len(data)))
	order.PutUint32(filename[16:20], 0)
	copy(filename[20:], data)
	if err := os.WriteFile(filepath.Join(directory, "database_4.tcd"), filename, 0o644); err != nil {
		t.Fatal(err)
	}
	return directory
}
