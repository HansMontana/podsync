package main

import (
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/playlists"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func preserveUnavailableFeedPlaylists(
	root string,
	cfg curation.Config,
	current catalog.Catalog,
	failedFeedIDs []int64,
	managed []string,
	files deviceport.DeviceFiles,
	fallbackPlans []playlistFallbackPlan,
	resolver media.PathResolver,
	playlistFiles []applicationdevice.PlaylistFile,
) ([]applicationdevice.PlaylistFile, []string, []applicationdevice.PlaylistFile, error) {
	missingSources := sourcesWithoutPersistedEpisodes(cfg, current, failedFeedIDs)
	if len(missingSources) == 0 {
		return playlistFiles, nil, nil, nil
	}
	managedSet := pathSet(managed)
	protected := make([]string, 0)
	preservedBriefings := make([]applicationdevice.PlaylistFile, 0)
	preservedPlaylists := make(map[string]struct{})
	missingLogicalIDs := make([]string, 0)
	knownLogicalIDs := make(map[string]struct{})
	for _, logical := range cfg.Feeds {
		if _, failed := missingSources[logical.Source]; failed {
			if _, exists := knownLogicalIDs[logical.ID]; !exists {
				missingLogicalIDs = append(missingLogicalIDs, logical.ID)
				knownLogicalIDs[logical.ID] = struct{}{}
			}
		}
	}
	for _, relative := range managed {
		for _, logicalID := range missingLogicalIDs {
			if !strings.HasPrefix(relative, path.Join("Podcasts", logicalID)+"/") {
				continue
			}
			exists, err := existingManagedAudio(root, relative, files)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("inspect media for failed source %q: %w", logicalID, err)
			}
			if exists {
				protected = appendUnique(protected, relative)
			}
		}
	}
	preserve := func(relative string, mediaDirectories map[string]struct{}) error {
		if _, exists := preservedPlaylists[relative]; exists {
			return nil
		}
		preservedPlaylists[relative] = struct{}{}
		content, paths, exists, err := previousPlaylistForPreservation(root, relative, managedSet, files, mediaDirectories)
		if err != nil {
			return err
		}
		if !exists {
			return nil
		}
		for index := range playlistFiles {
			if playlistFiles[index].Relative == relative {
				playlistFiles[index].Content = content
				break
			}
		}
		for _, mediaPath := range paths {
			protected = appendUnique(protected, mediaPath)
		}
		return nil
	}
	for _, logical := range cfg.Feeds {
		if _, failed := missingSources[logical.Source]; !failed {
			continue
		}
		relative := path.Join("Playlists", playlists.Filename(logical.Title, logical.ID)+".m3u8")
		if err := preserve(relative, mediaDirectoriesForSource(cfg, logical.Source)); err != nil {
			return nil, nil, nil, err
		}
	}
	for _, briefing := range cfg.Briefings {
		relative := path.Join("Playlists", playlists.Filename(briefing.Title, briefing.ID)+".m3u8")
		plan := fallbackPlanForPlaylist(fallbackPlans, relative)
		if plan == nil {
			continue
		}
		needsPreservation := false
		ambiguousMembership := false
		sectionCounts := make(map[string]int, len(plan.groups))
		for _, group := range plan.groups {
			sectionCounts[group.logicalID]++
		}
		for _, group := range plan.groups {
			source := sourceForLogical(cfg, group.logicalID)
			if _, missing := missingSources[source]; missing {
				needsPreservation = true
				if logicalFeedCountForSource(cfg, source) > 1 || sectionCounts[group.logicalID] > 1 {
					ambiguousMembership = true
				}
			}
		}
		if !needsPreservation {
			continue
		}
		if ambiguousMembership {
			mediaDirectories := mediaDirectoriesForBriefing(cfg, briefing)
			content, paths, exists, err := previousPlaylistForPreservation(root, relative, managedSet, files, mediaDirectories)
			if err != nil {
				return nil, nil, nil, err
			}
			if !exists || len(paths) == 0 {
				continue
			}
			for index := range playlistFiles {
				if playlistFiles[index].Relative == relative {
					playlistFiles[index].Content = content
					break
				}
			}
			preservedBriefings = append(preservedBriefings, applicationdevice.PlaylistFile{Relative: relative, Content: content})
			for _, mediaPath := range paths {
				protected = appendUnique(protected, mediaPath)
			}
			continue
		}
		previous, exists, err := previousPlaylistTracksByLogicalID(root, relative, managedSet, files, mediaDirectoriesForBriefing(cfg, briefing))
		if err != nil {
			return nil, nil, nil, err
		}
		if !exists {
			continue
		}
		var tracks []playlists.Track
		for groupIndex := range plan.groups {
			group := &plan.groups[groupIndex]
			if _, missing := missingSources[sourceForLogical(cfg, group.logicalID)]; missing {
				candidates := previous[group.logicalID]
				limit := group.limit
				if limit <= 0 || limit > len(candidates) {
					limit = len(candidates)
				}
				for _, track := range candidates[:limit] {
					group.preserved = append(group.preserved, track)
					tracks = append(tracks, track)
					mediaPath := strings.TrimPrefix(track.Path, "../")
					protected = appendUnique(protected, mediaPath)
				}
				previous[group.logicalID] = candidates[limit:]
				continue
			}
			for _, episode := range group.selected {
				tracks = append(tracks, playlists.Track{Episode: episode, Path: path.Join("..", resolver.RelativePathFor(episode))})
			}
		}
		for index := range playlistFiles {
			if playlistFiles[index].Relative == relative {
				playlistFiles[index].Content = playlists.M3U(tracks)
				break
			}
		}
	}
	return playlistFiles, protected, preservedBriefings, nil
}

func logicalFeedCountForSource(cfg curation.Config, source string) int {
	count := 0
	for _, logical := range cfg.Feeds {
		if logical.Source == source {
			count++
		}
	}
	return count
}

func mediaDirectoriesForSource(cfg curation.Config, source string) map[string]struct{} {
	directories := make(map[string]struct{})
	for _, logical := range cfg.Feeds {
		if logical.Source == source {
			directories[logical.ID] = struct{}{}
		}
	}
	return directories
}

func mediaDirectoriesForBriefing(cfg curation.Config, briefing curation.Briefing) map[string]struct{} {
	directories := make(map[string]struct{}, len(briefing.Sections))
	for _, section := range briefing.Sections {
		if directory := mediaDirectoriesForSource(cfg, sourceForLogical(cfg, section.Feed)); len(directory) > 0 {
			for logicalID := range directory {
				directories[logicalID] = struct{}{}
			}
		}
	}
	return directories
}

func fallbackPlanForPlaylist(plans []playlistFallbackPlan, relative string) *playlistFallbackPlan {
	for index := range plans {
		if plans[index].relative == relative {
			return &plans[index]
		}
	}
	return nil
}

func sourceForLogical(cfg curation.Config, logicalID string) string {
	for _, logical := range cfg.Feeds {
		if logical.ID == logicalID {
			return logical.Source
		}
	}
	return ""
}

func sourcesWithoutPersistedEpisodes(cfg curation.Config, current catalog.Catalog, failedFeedIDs []int64) map[string]struct{} {
	failed := make(map[int64]struct{}, len(failedFeedIDs))
	for _, feedID := range failedFeedIDs {
		failed[feedID] = struct{}{}
	}
	result := make(map[string]struct{})
	for _, source := range cfg.Sources {
		sourceURL, err := catalog.NormalizeURL(source.URL)
		if err != nil {
			continue
		}
		for _, feed := range current.Feeds {
			feedURL, err := catalog.NormalizeURL(feed.URL)
			if err != nil || feedURL != sourceURL {
				continue
			}
			if _, isFailed := failed[feed.ID]; !isFailed {
				break
			}
			hasEpisodes := false
			for _, episode := range current.Episodes {
				if episode.FeedID == feed.ID {
					hasEpisodes = true
					break
				}
			}
			if !hasEpisodes {
				result[source.ID] = struct{}{}
			}
			break
		}
	}
	return result
}

func previousPlaylistForPreservation(root, relative string, managed map[string]struct{}, files deviceport.DeviceFiles, mediaDirectories map[string]struct{}) ([]byte, []string, bool, error) {
	if _, exists := managed[relative]; !exists {
		return nil, nil, false, nil
	}
	fullPath, err := files.SafeDevicePath(root, relative, false)
	if err != nil {
		return nil, nil, false, fmt.Errorf("resolve previous playlist %q: %w", relative, err)
	}
	info, err := os.Lstat(fullPath)
	if os.IsNotExist(err) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("inspect previous playlist %q: %w", relative, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, nil, false, fmt.Errorf("previous playlist %q is not a regular file", relative)
	}
	contents, err := os.ReadFile(fullPath)
	if err != nil {
		return nil, nil, false, fmt.Errorf("read previous playlist %q: %w", relative, err)
	}
	result := []string{"#EXTM3U"}
	var pendingTitle string
	var protected []string
	for _, line := range strings.Split(string(contents), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "#EXTM3U" {
			continue
		}
		if strings.HasPrefix(line, "#EXTINF:") {
			pendingTitle = line
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, "../Podcasts/") {
			pendingTitle = ""
			continue
		}
		relativeMedia := strings.TrimPrefix(line, "../")
		parts := strings.Split(relativeMedia, "/")
		if path.Clean(relativeMedia) != relativeMedia || len(parts) != 3 || parts[0] != "Podcasts" || parts[1] == "" || parts[2] == "" {
			pendingTitle = ""
			continue
		}
		if _, expectedDirectory := mediaDirectories[parts[1]]; !expectedDirectory {
			pendingTitle = ""
			continue
		}
		if _, exists := managed[relativeMedia]; !exists {
			pendingTitle = ""
			continue
		}
		exists, err := existingManagedAudio(root, relativeMedia, files)
		if err != nil {
			return nil, nil, false, fmt.Errorf("inspect previous playlist episode %q: %w", relativeMedia, err)
		}
		if exists {
			if pendingTitle != "" {
				result = append(result, pendingTitle)
			}
			result = append(result, path.Join("..", relativeMedia))
			protected = appendUnique(protected, relativeMedia)
		}
		pendingTitle = ""
	}
	return []byte(strings.Join(result, "\n") + "\n"), protected, true, nil
}

func previousPlaylistTracksByLogicalID(root, relative string, managed map[string]struct{}, files deviceport.DeviceFiles, mediaDirectories map[string]struct{}) (map[string][]playlists.Track, bool, error) {
	content, _, exists, err := previousPlaylistForPreservation(root, relative, managed, files, mediaDirectories)
	if err != nil || !exists {
		return nil, exists, err
	}
	tracks := make(map[string][]playlists.Track)
	var title string
	var duration time.Duration
	for _, line := range strings.Split(string(content), "\n") {
		if strings.HasPrefix(line, "#EXTINF:") {
			metadata, parsedTitle, found := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			if found {
				seconds, parseErr := strconv.ParseInt(metadata, 10, 64)
				if parseErr == nil && seconds > 0 {
					duration = time.Duration(seconds) * time.Second
				} else {
					duration = 0
				}
				title = parsedTitle
			}
			continue
		}
		mediaPath := strings.TrimPrefix(strings.TrimSpace(line), "../")
		parts := strings.Split(mediaPath, "/")
		if len(parts) == 3 && parts[0] == "Podcasts" && parts[1] != "" && title != "" {
			tracks[parts[1]] = append(tracks[parts[1]], playlists.Track{
				Episode: catalog.Episode{Title: title, Duration: duration},
				Path:    path.Join("..", mediaPath),
			})
		}
		title = ""
		duration = 0
	}
	return tracks, true, nil
}
