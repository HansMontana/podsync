package tomlconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/BurntSushi/toml"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

type configDTO struct {
	Sources      []sourceFeedDTO  `toml:"source"`
	Feeds        []logicalFeedDTO `toml:"feed"`
	Briefings    []briefingDTO    `toml:"briefing"`
	Trash        *trashDTO        `toml:"trash"`
	Integrations *integrationsDTO `toml:"integrations"`
}

type trashDTO struct {
	Title string `toml:"title"`
	Limit int    `toml:"limit"`
}

type integrationsDTO struct {
	Rockbox rockboxIntegrationDTO `toml:"rockbox"`
}

type rockboxIntegrationDTO struct {
	TagCacheUpdateMarker bool `toml:"tagcache_update_marker"`
}

type sourceFeedDTO struct {
	ID  string `toml:"id"`
	URL string `toml:"url"`
}

type logicalFeedDTO struct {
	ID           string    `toml:"id"`
	Title        string    `toml:"title"`
	Artist       string    `toml:"artist"`
	Source       string    `toml:"source"`
	Archive      bool      `toml:"archive"`
	Order        string    `toml:"order"`
	Limit        int       `toml:"limit"`
	UnplayedOnly bool      `toml:"unplayed_only"`
	Filter       filterDTO `toml:"filter"`
}

type filterDTO struct {
	TitleContains       string   `toml:"title_contains"`
	DescriptionContains string   `toml:"description_contains"`
	TitleExcludes       []string `toml:"title_excludes"`
}

type briefingDTO struct {
	ID       string               `toml:"id"`
	Title    string               `toml:"title"`
	Sections []briefingSectionDTO `toml:"section"`
}

type briefingSectionDTO struct {
	Feed         string `toml:"feed"`
	Order        string `toml:"order"`
	Limit        int    `toml:"limit"`
	UnplayedOnly bool   `toml:"unplayed_only"`
}

func Load(path string) (curation.Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return curation.Config{}, fmt.Errorf("open config: %w", err)
	}
	defer file.Close()

	return Parse(file)
}

// Format parses TOML and writes a normalized document without comments. Since
// it uses the decoded TOML document rather than a runtime config struct, keys
// omitted by the author remain omitted. Array-of-table order is preserved.
func Format(input []byte) ([]byte, error) {
	var document map[string]any
	if _, err := toml.Decode(string(input), &document); err != nil {
		return nil, fmt.Errorf("decode TOML document: %w", err)
	}
	var formatted bytes.Buffer
	if err := toml.NewEncoder(&formatted).Encode(document); err != nil {
		return nil, fmt.Errorf("format TOML document: %w", err)
	}
	return formatted.Bytes(), nil
}

// SaveFormatted formats TOML and atomically writes it to path. The caller is
// responsible for validating the document against its configuration schema.
func SaveFormatted(path string, input []byte) error {
	formatted, err := Format(input)
	if err != nil {
		return err
	}
	return writeAtomic(path, formatted)
}

func writeAtomic(path string, contents []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".podsync-config-*")
	if err != nil {
		return fmt.Errorf("create temporary config: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o644); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("set config permissions: %w", err)
	}
	if _, err := temporary.Write(contents); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write temporary config: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary config: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("install config: %w", err)
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("open config directory for sync: %w", err)
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	if syncErr != nil && !errors.Is(syncErr, syscall.EINVAL) && !errors.Is(syncErr, syscall.ENOTSUP) {
		return fmt.Errorf("sync config directory: %w", syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close config directory after sync: %w", closeErr)
	}
	return nil
}

func Parse(r io.Reader) (curation.Config, error) {
	var decoded configDTO
	metadata, err := toml.NewDecoder(r).Decode(&decoded)
	if err != nil {
		return curation.Config{}, fmt.Errorf("decode config: %w", err)
	}
	if undecoded := metadata.Undecoded(); len(undecoded) > 0 {
		return curation.Config{}, fmt.Errorf("unknown configuration key %q", undecoded[0])
	}
	cfg := fromDTO(decoded)
	if err := cfg.Validate(); err != nil {
		return curation.Config{}, fmt.Errorf("validate config: %w", err)
	}
	return cfg, nil
}

func fromDTO(dto configDTO) curation.Config {
	result := curation.Config{
		Sources:   make([]curation.SourceFeed, len(dto.Sources)),
		Feeds:     make([]curation.LogicalFeed, len(dto.Feeds)),
		Briefings: make([]curation.Briefing, len(dto.Briefings)),
	}
	if dto.Trash != nil {
		result.Trash = &curation.TrashConfig{Title: dto.Trash.Title, Limit: dto.Trash.Limit}
	}
	if dto.Integrations != nil {
		result.Integrations.Rockbox.TagCacheUpdateMarker = dto.Integrations.Rockbox.TagCacheUpdateMarker
	}
	for i, source := range dto.Sources {
		result.Sources[i] = curation.SourceFeed{ID: source.ID, URL: source.URL}
	}
	for i, feed := range dto.Feeds {
		result.Feeds[i] = curation.LogicalFeed{
			ID: feed.ID, Title: feed.Title, Artist: feed.Artist, Source: feed.Source,
			Archive: feed.Archive, Order: curation.Order(feed.Order), Limit: feed.Limit,
			UnplayedOnly: feed.UnplayedOnly,
			Filter: curation.Filter{
				TitleContains: feed.Filter.TitleContains, DescriptionContains: feed.Filter.DescriptionContains,
				TitleExcludes: feed.Filter.TitleExcludes,
			},
		}
	}
	for i, briefing := range dto.Briefings {
		result.Briefings[i] = curation.Briefing{ID: briefing.ID, Title: briefing.Title, Sections: make([]curation.BriefingSection, len(briefing.Sections))}
		for j, section := range briefing.Sections {
			result.Briefings[i].Sections[j] = curation.BriefingSection{
				Feed: section.Feed, Order: curation.Order(section.Order), Limit: section.Limit, UnplayedOnly: section.UnplayedOnly,
			}
		}
	}
	return result
}
