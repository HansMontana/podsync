package main

import (
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/playlists"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
	"github.com/HansMontana/podsync/internal/domain/playback"
)

type playlistFallbackPlan struct {
	relative string
	groups   []playlistFallbackGroup
}

type playlistFallbackGroup struct {
	logicalID string
	limit     int
	selected  []catalog.Episode
	ordered   []catalog.Episode
	previous  map[string]struct{}
}

func previousPlaylistPaths(root, relative string, managed map[string]struct{}, files deviceport.DeviceFiles) (map[string]struct{}, error) {
	if _, exists := managed[relative]; !exists {
		return nil, nil
	}
	playlistPath, err := files.SafeDevicePath(root, relative, false)
	if err != nil {
		return nil, fmt.Errorf("resolve previous playlist %q: %w", relative, err)
	}
	info, err := os.Lstat(playlistPath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect previous playlist %q: %w", relative, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("previous playlist %q is not a regular file", relative)
	}
	contents, err := os.ReadFile(playlistPath)
	if err != nil {
		return nil, fmt.Errorf("read previous playlist %q: %w", relative, err)
	}
	result := make(map[string]struct{})
	for _, line := range strings.Split(string(contents), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "../")
		if !strings.HasPrefix(line, "Podcasts/") {
			continue
		}
		if _, exists := managed[line]; exists {
			result[line] = struct{}{}
		}
	}
	return result, nil
}

func makeLogicalPlaylistFallbackPlan(cfg curation.Config, current catalog.Catalog, logical curation.LogicalFeed, states map[string]playback.State, relative string, previous map[string]struct{}, resolver media.PathResolver, managed map[string]struct{}) (playlistFallbackPlan, error) {
	selected, err := curation.FeedForPlaylist(cfg, current, logical.ID, states)
	if err != nil {
		return playlistFallbackPlan{}, err
	}
	unplayedOnly := logical.UnplayedOnly && !logical.Archive
	ordered, err := curation.FeedOrdered(cfg, current, logical.ID, states, unplayedOnly, logical.Order)
	if err != nil {
		return playlistFallbackPlan{}, err
	}
	return playlistFallbackPlan{
		relative: relative,
		groups: []playlistFallbackGroup{
			makePlaylistFallbackGroup(logical.ID, len(selected), selected, ordered, previous, resolver, managed),
		},
	}, nil
}

func makeBriefingPlaylistFallbackPlan(cfg curation.Config, current catalog.Catalog, briefing curation.Briefing, states map[string]playback.State, relative string, previous map[string]struct{}, resolver media.PathResolver, managed map[string]struct{}) (playlistFallbackPlan, error) {
	groups := make([]playlistFallbackGroup, 0, len(briefing.Sections))
	for _, section := range briefing.Sections {
		ordered, err := curation.FeedOrdered(cfg, current, section.Feed, states, false, section.Order)
		if err != nil {
			return playlistFallbackPlan{}, err
		}
		selected := append([]catalog.Episode(nil), ordered...)
		if len(selected) > section.Limit {
			selected = selected[:section.Limit]
		}
		if section.UnplayedOnly {
			unplayed := selected[:0]
			for _, episode := range selected {
				if !states[episode.IdentityKey()].Consumed() {
					unplayed = append(unplayed, episode)
				}
			}
			selected = unplayed
		}
		fallbackOrder := ordered
		if section.UnplayedOnly {
			fallbackOrder = make([]catalog.Episode, 0, len(ordered))
			for _, episode := range ordered {
				if !states[episode.IdentityKey()].Consumed() {
					fallbackOrder = append(fallbackOrder, episode)
				}
			}
		}
		groups = append(groups, makePlaylistFallbackGroup(section.Feed, section.Limit, selected, fallbackOrder, previous, resolver, managed))
	}
	return playlistFallbackPlan{relative: relative, groups: groups}, nil
}

func makePlaylistFallbackGroup(logicalID string, limit int, selected, ordered []catalog.Episode, previous map[string]struct{}, resolver media.PathResolver, managed map[string]struct{}) playlistFallbackGroup {
	listed := make(map[string]struct{})
	for _, episode := range ordered {
		relative := resolver.RelativePathFor(episode)
		if _, inPlaylist := previous[relative]; !inPlaylist {
			continue
		}
		if _, isManaged := managed[relative]; isManaged {
			listed[episode.IdentityKey()] = struct{}{}
		}
	}
	return playlistFallbackGroup{logicalID: logicalID, limit: limit, selected: selected, ordered: ordered, previous: listed}
}

func addPreviouslyListedFallbacks(
	root string,
	files deviceport.DeviceFiles,
	resolver media.PathResolver,
	episodePaths map[string]string,
	plans []playlistFallbackPlan,
	unavailable map[string]catalog.Episode,
	playlistFiles []applicationdevice.PlaylistFile,
) ([]applicationdevice.PlaylistFile, []string, error) {
	additionalPaths := make([]string, 0)
	updated := append([]applicationdevice.PlaylistFile(nil), playlistFiles...)
	for _, plan := range plans {
		var tracks []playlists.Track
		changed := false
		for _, group := range plan.groups {
			missing := 0
			selected := make(map[string]struct{}, len(group.selected))
			for _, episode := range group.selected {
				identity := episode.IdentityKey()
				selected[identity] = struct{}{}
				if _, failed := unavailable[identity]; failed {
					missing++
					changed = true
				}
			}
			for _, episode := range group.ordered {
				identity := episode.IdentityKey()
				if _, failed := unavailable[identity]; failed {
					continue
				}
				_, wasSelected := selected[identity]
				if !wasSelected {
					if missing == 0 {
						continue
					}
					if _, wasListed := group.previous[identity]; !wasListed {
						continue
					}
				}
				relative := episodePaths[identity]
				if relative == "" {
					relative = resolver.RelativePathFor(episode)
				}
				if !wasSelected {
					exists, err := existingManagedAudio(root, relative, files)
					if err != nil {
						return nil, nil, fmt.Errorf("inspect fallback episode %q: %w", episode.Title, err)
					}
					if !exists {
						continue
					}
					missing--
					additionalPaths = appendUnique(additionalPaths, relative)
				}
				tracks = append(tracks, playlists.Track{Episode: episode, Path: path.Join("..", relative)})
			}
		}
		if !changed {
			continue
		}
		for index := range updated {
			if updated[index].Relative == plan.relative {
				updated[index].Content = playlists.M3U(tracks)
				break
			}
		}
	}
	return updated, additionalPaths, nil
}

func appendManagedFallbackPaths(content []byte, paths []string) []byte {
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	seen := make(map[string]struct{}, len(lines)+len(paths))
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			seen[strings.TrimSpace(line)] = struct{}{}
		}
	}
	for _, relative := range paths {
		if _, exists := seen[relative]; exists {
			continue
		}
		lines = append(lines, relative)
		seen[relative] = struct{}{}
	}
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func removeFallbacksFromTrash(trash *plannedTrash, paths []string, playlistFiles []applicationdevice.PlaylistFile) {
	if trash == nil || !trash.enabled || len(paths) == 0 {
		return
	}
	removed := pathSet(paths)
	entries := trash.state.Entries[:0]
	for _, entry := range trash.state.Entries {
		if _, active := removed[entry.Relative]; !active {
			entries = append(entries, entry)
		}
	}
	trash.state.Entries = entries
	trash.state.PendingDeletes = filterPaths(trash.state.PendingDeletes, removed)
	trash.preserve = filterPaths(trash.preserve, removed)
	trash.audioPaths = filterPaths(trash.audioPaths, removed)
	trash.added = filterPaths(trash.added, removed)
	trash.retained = filterPaths(trash.retained, removed)
	if trash.playlist == nil {
		return
	}
	tracks := make([]playlists.Track, len(trash.state.Entries))
	for index, entry := range trash.state.Entries {
		tracks[index] = playlists.Track{
			Episode: catalog.Episode{Title: entry.Title, Duration: time.Duration(entry.DurationSeconds) * time.Second},
			Path:    path.Join("..", entry.Relative),
		}
	}
	trash.playlist.Content = playlists.M3U(tracks)
	for index := range playlistFiles {
		if playlistFiles[index].Relative == trash.playlist.Relative {
			playlistFiles[index].Content = trash.playlist.Content
		}
	}
}

func filterPaths(paths []string, remove map[string]struct{}) []string {
	filtered := make([]string, 0, len(paths))
	for _, relative := range paths {
		if _, excluded := remove[relative]; !excluded {
			filtered = append(filtered, relative)
		}
	}
	return filtered
}

func savePendingTrashAfterFallback(layout devicefs.Layout, trash plannedTrash, verify func() error) error {
	if !trash.enabled {
		return nil
	}
	if verify != nil {
		if err := verify(); err != nil {
			return fmt.Errorf("verify device before updating pending Trash state: %w", err)
		}
	}
	if err := layout.SavePendingTrashState(trash.state); err != nil {
		return fmt.Errorf("update pending Trash state after preserving fallback media: %w", err)
	}
	return nil
}
