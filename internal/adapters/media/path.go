package media

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/HansMontana/podsync/internal/domain/catalog"
)

// Resolver maps durable source-feed IDs to logical-feed IDs for device paths.
type Resolver map[int64]string

type PathResolver interface {
	RelativePathFor(catalog.Episode) string
	SourcePathFor(catalog.Episode) string
	PathForExtension(catalog.Episode, string) (string, error)
}

type ResolverWithManagedPaths struct {
	Fallback    Resolver
	Paths       map[string]string
	SourcePaths map[string]string
}

const maxMediaFilenameBytes = 255

// RelativePathFor returns the logical-feed path for an episode.
func (r Resolver) RelativePathFor(e catalog.Episode) string {
	return r.relativePathForExtension(e, extension(e))
}

func (r Resolver) SourcePathFor(e catalog.Episode) string {
	return r.RelativePathFor(e)
}

func (r Resolver) PathForExtension(e catalog.Episode, extension string) (string, error) {
	if !validExtension(extension) {
		return "", fmt.Errorf("invalid media extension %q", extension)
	}
	return r.relativePathForExtension(e, strings.ToLower(extension)), nil
}

func (r Resolver) relativePathForExtension(e catalog.Episode, extension string) string {
	logicalID := r[e.FeedID]
	date := "unknown-date"
	if !e.PublishedAt.IsZero() {
		date = e.PublishedAt.UTC().Format("2006-01-02")
	}
	suffix := fmt.Sprintf(" - %s -- %s%s", date, IdentityHash(e), extension)
	title := truncateUTF8Prefix(sanitizeTitle(e.Title), maxMediaFilenameBytes-len(suffix))
	return path.Join("Podcasts", logicalID, title+suffix)
}

// legacyRelativePathFor reproduces the source-derived filename before byte
// bounding. It is used only to preserve the established unsigned reuse rule
// for an exact committed source path.
func (r Resolver) legacyRelativePathFor(e catalog.Episode) string {
	date := "unknown-date"
	if !e.PublishedAt.IsZero() {
		date = e.PublishedAt.UTC().Format("2006-01-02")
	}
	name := fmt.Sprintf("%s - %s -- %s%s", sanitizeTitle(e.Title), date, IdentityHash(e), extension(e))
	return path.Join("Podcasts", r[e.FeedID], name)
}

func truncateUTF8Prefix(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	for index, character := range value {
		if index+utf8.RuneLen(character) > maxBytes {
			return value[:index]
		}
	}
	return value
}

// WithManagedPaths reuses committed device paths for episodes with the same
// stable identity. Later paths win so a current extension takes precedence over
// preserved paths from the previous sync.
func (r Resolver) WithManagedPaths(episodes []catalog.Episode, managed []string) ResolverWithManagedPaths {
	candidates := make(map[string]string, len(managed))
	managedSet := make(map[string]struct{}, len(managed))
	for _, relative := range managed {
		managedSet[relative] = struct{}{}
		if !strings.HasPrefix(relative, "Podcasts/") {
			continue
		}
		hash := identityHashFromRelativePath(relative)
		if hash == "" {
			continue
		}
		key := path.Join(path.Dir(relative), hash)
		candidates[key] = relative
	}

	overrides := make(map[string]string)
	sourcePaths := make(map[string]string)
	for _, episode := range episodes {
		fallbackPath := r.RelativePathFor(episode)
		key := path.Join(path.Dir(fallbackPath), IdentityHash(episode))
		if relative, exists := candidates[key]; exists {
			overrides[episode.IdentityKey()] = relative
		}
		legacySourcePath := r.legacyRelativePathFor(episode)
		if _, exists := managedSet[legacySourcePath]; exists {
			sourcePaths[episode.IdentityKey()] = legacySourcePath
		}
	}
	return ResolverWithManagedPaths{Fallback: r, Paths: overrides, SourcePaths: sourcePaths}
}

func (r ResolverWithManagedPaths) RelativePathFor(e catalog.Episode) string {
	if relative := r.Paths[e.IdentityKey()]; relative != "" {
		return relative
	}
	return r.Fallback.RelativePathFor(e)
}

func (r ResolverWithManagedPaths) SourcePathFor(e catalog.Episode) string {
	if relative := r.SourcePaths[e.IdentityKey()]; relative != "" {
		return relative
	}
	return r.Fallback.RelativePathFor(e)
}

func (r ResolverWithManagedPaths) PathForExtension(e catalog.Episode, extension string) (string, error) {
	return r.Fallback.PathForExtension(e, extension)
}

// IdentityHash returns the short identity suffix used in managed filenames.
func IdentityHash(e catalog.Episode) string {
	sum := sha256.Sum256([]byte(e.IdentityKey()))
	return hex.EncodeToString(sum[:])[:12]
}

// IdentityHashFromRelativePath returns the stable episode hash encoded in a
// podsync-managed podcast filename, or an empty string for other paths.
func IdentityHashFromRelativePath(relative string) string {
	return identityHashFromRelativePath(relative)
}

func sanitizeTitle(value string) string {
	var result strings.Builder
	for _, character := range strings.TrimSpace(value) {
		if unicode.IsLetter(character) || unicode.IsNumber(character) || strings.ContainsRune(" .,_-'()&!", character) {
			result.WriteRune(character)
			continue
		}
		result.WriteRune(' ')
	}
	clean := strings.Join(strings.Fields(result.String()), " ")
	clean = strings.Trim(clean, " .-_'")
	if clean == "" {
		return "episode"
	}
	const maxTitleRunes = 120
	runes := []rune(clean)
	if len(runes) > maxTitleRunes {
		clean = strings.TrimSpace(string(runes[:maxTitleRunes]))
	}
	return clean
}

func extension(e catalog.Episode) string {
	switch strings.ToLower(strings.TrimSpace(e.Enclosure.Type)) {
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/mp4", "audio/x-m4a", "audio/m4a":
		return ".m4a"
	case "audio/ogg":
		return ".ogg"
	case "audio/opus":
		return ".opus"
	case "audio/flac":
		return ".flac"
	}

	parsed, err := url.Parse(e.Enclosure.URL)
	if err == nil {
		if ext := path.Ext(parsed.Path); validExtension(ext) {
			return strings.ToLower(ext)
		}
	}
	return ".audio"
}

func validExtension(value string) bool {
	if len(value) < 2 || len(value) > 8 || value[0] != '.' {
		return false
	}
	for _, character := range value[1:] {
		if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func identityHashFromRelativePath(relative string) string {
	name := path.Base(relative)
	marker := strings.LastIndex(name, " -- ")
	if marker < 0 {
		return ""
	}
	hash := strings.TrimSuffix(name[marker+4:], path.Ext(name))
	if len(hash) != 12 {
		return ""
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return ""
	}
	return strings.ToLower(hash)
}
