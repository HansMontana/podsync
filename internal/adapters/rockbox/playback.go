package rockbox

import (
	"path"
	"sort"
	"strings"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	domainplayback "github.com/HansMontana/podsync/internal/domain/playback"
)

type Record struct {
	Path         string
	Known        bool
	PlayCount    int
	LastPlayed   time.Time
	Skipped      bool
	LogKnown     bool
	LogCompleted bool
}

type identityPath struct {
	Directory string
	Hash      string
}

func MergeRecords(records []Record) []Record {
	byPath := make(map[string]Record, len(records))
	for _, record := range records {
		if !record.Known {
			continue
		}
		key := normalizePath(record.Path)
		if key == "" {
			continue
		}
		current := byPath[key]
		current.Path = record.Path
		current.Known = true
		current.PlayCount += record.PlayCount
		current.Skipped = current.Skipped || record.Skipped
		current.LogKnown = current.LogKnown || record.LogKnown
		current.LogCompleted = current.LogCompleted || record.LogCompleted
		if record.LastPlayed.After(current.LastPlayed) {
			current.LastPlayed = record.LastPlayed
		}
		byPath[key] = current
	}
	result := make([]Record, 0, len(byPath))
	for _, record := range byPath {
		result = append(result, record)
	}
	sort.Slice(result, func(i, j int) bool {
		return normalizePath(result[i].Path) < normalizePath(result[j].Path)
	})
	return result
}

// PreferRecords keeps TagCache counts while merging matching playback-log
// completion, partial-playback, and timestamp evidence. Logs fill missing paths.
func PreferRecords(primary, fallback []Record) []Record {
	byPath := make(map[string]Record, len(primary)+len(fallback))
	for _, record := range primary {
		if !record.Known {
			continue
		}
		if key := normalizePath(record.Path); key != "" {
			byPath[key] = record
		}
	}
	for _, record := range fallback {
		if !record.Known {
			continue
		}
		key := normalizePath(record.Path)
		if key == "" {
			continue
		}
		if current, exists := byPath[key]; !exists {
			byPath[key] = record
		} else {
			if record.PlayCount > 0 && current.PlayCount == 0 {
				// A valid log proves playback after an uncommitted TagCache update.
				current.PlayCount = record.PlayCount
			}
			if record.LastPlayed.After(current.LastPlayed) {
				current.LastPlayed = record.LastPlayed
			}
			current.Skipped = current.Skipped || record.Skipped
			current.LogKnown = current.LogKnown || record.LogKnown
			current.LogCompleted = current.LogCompleted || record.LogCompleted
			byPath[key] = current
		}
	}

	result := make([]Record, 0, len(byPath))
	for _, record := range byPath {
		result = append(result, record)
	}
	sort.Slice(result, func(i, j int) bool {
		return normalizePath(result[i].Path) < normalizePath(result[j].Path)
	})
	return result
}

// ForEpisodesWithResolver matches device records by current logical media
// paths. Episodes without a trusted matching record remain unknown and
// therefore unplayed.
func ForEpisodesWithResolver(episodes []catalog.Episode, records []Record, resolver media.PathResolver) map[string]domainplayback.State {
	byPath := make(map[string]domainplayback.State, len(records))
	byIdentityHash := make(map[identityPath]domainplayback.State, len(records))
	for _, record := range records {
		if !record.Known {
			continue
		}
		key := normalizePath(record.Path)
		if key == "" {
			continue
		}
		byPath[key] = mergeState(byPath[key], record)
		if hash := media.IdentityHashFromRelativePath(key); hash != "" {
			identity := identityPath{Directory: path.Dir(key), Hash: hash}
			byIdentityHash[identity] = mergeState(byIdentityHash[identity], record)
		}
	}

	result := make(map[string]domainplayback.State, len(episodes))
	for _, current := range episodes {
		relative := normalizePath(resolver.RelativePathFor(current))
		state, exists := byPath[relative]
		if !exists {
			identity := identityPath{Directory: path.Dir(relative), Hash: media.IdentityHash(current)}
			if hashed, found := byIdentityHash[identity]; found {
				state, exists = hashed, true
			}
		}
		if exists {
			result[current.IdentityKey()] = state
		} else {
			result[current.IdentityKey()] = domainplayback.State{}
		}
	}
	return result
}

func mergeState(current domainplayback.State, record Record) domainplayback.State {
	current.Known = true
	if record.PlayCount > current.PlayCount {
		current.PlayCount = record.PlayCount
	}
	if record.LastPlayed.After(current.LastPlayed) {
		current.LastPlayed = record.LastPlayed
	}
	current.Skipped = current.Skipped || record.Skipped
	current.LogKnown = current.LogKnown || record.LogKnown
	current.LogCompleted = current.LogCompleted || record.LogCompleted
	return current
}

func normalizePath(value string) string {
	value = strings.ReplaceAll(value, "\\", "/")
	value = strings.TrimPrefix(value, "/")
	if strings.HasPrefix(value, "<") {
		if volumeEnd := strings.Index(value, ">/"); volumeEnd > 0 {
			value = value[volumeEnd+2:]
		}
	}
	clean := path.Clean(value)
	if clean == "." || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}
