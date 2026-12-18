package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/playlists"
	applicationdevice "github.com/HansMontana/podsync/internal/application/device"
	"github.com/HansMontana/podsync/internal/application/deviceport"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

type plannedTrash struct {
	state      devicefs.TrashState
	playlist   *applicationdevice.PlaylistFile
	preserve   []string
	audioPaths []string
	added      []string
	retained   []string
	enabled    bool
}

func pathSet(paths []string) map[string]struct{} {
	result := make(map[string]struct{}, len(paths))
	for _, relative := range paths {
		result[relative] = struct{}{}
	}
	return result
}

func planTrash(
	deviceRoot string,
	config *curation.TrashConfig,
	current catalog.Catalog,
	active map[string]catalog.Episode,
	previous devicefs.TrashState,
	managed []string,
	resolver media.PathResolver,
	files deviceport.DeviceFiles,
	now time.Time,
) (plannedTrash, error) {
	managedSet := pathSet(managed)
	var ownedEntries []devicefs.TrashEntry
	for _, entry := range previous.Entries {
		if _, owned := managedSet[entry.Relative]; owned {
			ownedEntries = append(ownedEntries, entry)
		}
	}
	if len(previous.Entries) > 0 {
		previous.Entries = ownedEntries
	}
	var ownedPendingDeletes []string
	for _, relative := range previous.PendingDeletes {
		if _, owned := managedSet[relative]; owned {
			ownedPendingDeletes = append(ownedPendingDeletes, relative)
		}
	}
	if len(previous.PendingDeletes) > 0 {
		previous.PendingDeletes = ownedPendingDeletes
	}

	activeIdentities := make(map[string]struct{}, len(active))
	activeHashes := make(map[string]struct{}, len(active))
	activePaths := make(map[string]struct{}, len(active))
	for identity, episode := range active {
		activeIdentities[identity] = struct{}{}
		activeHashes[media.IdentityHash(episode)] = struct{}{}
		if resolver != nil {
			activePaths[resolver.RelativePathFor(episode)] = struct{}{}
		}
	}
	if config == nil {
		result := plannedTrash{state: previous}
		for _, entry := range previous.Entries {
			if _, activePath := activePaths[entry.Relative]; activePath {
				continue
			}
			exists, err := existingManagedAudio(deviceRoot, entry.Relative, files)
			if err != nil {
				return plannedTrash{}, err
			}
			if exists {
				result.preserve = appendUnique(result.preserve, entry.Relative)
				result.audioPaths = appendUnique(result.audioPaths, entry.Relative)
				result.retained = appendUnique(result.retained, entry.Relative)
			}
		}
		if previous.Playlist != "" {
			exists, err := existingManagedFile(deviceRoot, previous.Playlist, files)
			if err != nil {
				return plannedTrash{}, err
			}
			if exists {
				result.preserve = appendUnique(result.preserve, previous.Playlist)
			}
		}
		return result, nil
	}
	if config.Limit <= 0 {
		return plannedTrash{}, fmt.Errorf("Trash limit must be positive")
	}
	if now.IsZero() {
		now = time.Now()
	}
	admissionTime := now.UTC()
	for _, entry := range previous.Entries {
		if !admissionTime.After(entry.EnteredAt) {
			admissionTime = entry.EnteredAt.Add(time.Nanosecond)
		}
	}

	episodeByHash := make(map[string]catalog.Episode, len(current.Episodes))
	ambiguousHash := make(map[string]struct{})
	for _, episode := range current.Episodes {
		hash := media.IdentityHash(episode)
		if _, ambiguous := ambiguousHash[hash]; ambiguous {
			continue
		}
		if _, exists := episodeByHash[hash]; exists {
			delete(episodeByHash, hash)
			ambiguousHash[hash] = struct{}{}
			continue
		}
		episodeByHash[hash] = episode
	}

	previousByPath := make(map[string]devicefs.TrashEntry, len(previous.Entries))
	previousByIdentity := make(map[string]devicefs.TrashEntry, len(previous.Entries))
	candidatePaths := make([]string, 0, len(managed)+len(previous.Entries))
	for _, entry := range previous.Entries {
		previousByPath[entry.Relative] = entry
		if entry.Identity != "" {
			previousByIdentity[entry.Identity] = entry
		}
		candidatePaths = appendUnique(candidatePaths, entry.Relative)
	}
	pendingDeletes := make(map[string]struct{}, len(previous.PendingDeletes))
	for _, relative := range previous.PendingDeletes {
		pendingDeletes[relative] = struct{}{}
		candidatePaths = appendUnique(candidatePaths, relative)
	}
	for _, relative := range managed {
		if strings.HasPrefix(relative, "Podcasts/") {
			candidatePaths = appendUnique(candidatePaths, relative)
		}
	}

	entries := make([]devicefs.TrashEntry, 0, len(candidatePaths))
	newEntries := make(map[string]struct{}, len(candidatePaths))
	var discarded []string
	seenPaths := make(map[string]struct{}, len(candidatePaths))
	seenIdentities := make(map[string]struct{}, len(candidatePaths))
	for _, relative := range candidatePaths {
		if _, exists := seenPaths[relative]; exists {
			continue
		}
		seenPaths[relative] = struct{}{}
		if _, activePath := activePaths[relative]; activePath {
			continue
		}
		exists, err := existingManagedAudio(deviceRoot, relative, files)
		if err != nil {
			return plannedTrash{}, err
		}
		if !exists {
			continue
		}

		hash := media.IdentityHashFromRelativePath(relative)
		if _, activeHash := activeHashes[hash]; hash != "" && activeHash {
			continue
		}
		if _, wasPendingDelete := pendingDeletes[relative]; wasPendingDelete {
			discarded = appendUnique(discarded, relative)
			continue
		}
		episode, matched := episodeByHash[hash]
		var prior devicefs.TrashEntry
		priorFound := false
		if matched {
			if _, isActive := activeIdentities[episode.IdentityKey()]; isActive {
				continue
			}
			prior, priorFound = previousByIdentity[episode.IdentityKey()]
		}
		if !priorFound {
			prior, priorFound = previousByPath[relative]
		}
		identity := ""
		if matched {
			identity = episode.IdentityKey()
		} else if priorFound {
			identity = prior.Identity
		}
		if identity != "" {
			if _, isActive := activeIdentities[identity]; isActive {
				continue
			}
			if _, seen := seenIdentities[identity]; seen {
				continue
			}
			seenIdentities[identity] = struct{}{}
		}

		entry := devicefs.TrashEntry{Relative: relative, EnteredAt: admissionTime}
		if priorFound {
			entry = prior
			entry.Relative = relative
		} else {
			newEntries[relative] = struct{}{}
		}
		if matched {
			entry.Identity = episode.IdentityKey()
			if episode.Title != "" {
				entry.Title = episode.Title
			}
			if episode.Duration > 0 {
				entry.DurationSeconds = int64(episode.Duration / time.Second)
			}
			if !episode.PublishedAt.IsZero() {
				entry.PublishedAt = episode.PublishedAt
			}
		}
		if entry.PublishedAt.IsZero() {
			_, entry.PublishedAt = titleAndDateFromManagedPath(relative)
		}
		if strings.TrimSpace(entry.Title) == "" {
			entry.Title, entry.PublishedAt = titleAndDateFromManagedPath(relative)
			if entry.Title == "" {
				entry.Title = filepath.Base(relative)
			}
		}
		entries = append(entries, entry)
	}

	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].EnteredAt.Equal(entries[j].EnteredAt) {
			return entries[i].EnteredAt.After(entries[j].EnteredAt)
		}
		if !entries[i].PublishedAt.Equal(entries[j].PublishedAt) {
			return entries[i].PublishedAt.After(entries[j].PublishedAt)
		}
		if entries[i].Identity != entries[j].Identity {
			return entries[i].Identity < entries[j].Identity
		}
		return entries[i].Relative < entries[j].Relative
	})
	if len(entries) > config.Limit {
		for _, entry := range entries[config.Limit:] {
			discarded = appendUnique(discarded, entry.Relative)
		}
		entries = entries[:config.Limit]
	}

	playlistRelative := path.Join("Playlists", playlists.Filename(config.EffectiveTitle(), curation.DefaultTrashPlaylistTitle)+".m3u8")
	tracks := make([]playlists.Track, len(entries))
	result := plannedTrash{
		state:    devicefs.TrashState{Playlist: playlistRelative, Entries: entries, PendingDeletes: discarded},
		playlist: &applicationdevice.PlaylistFile{Relative: playlistRelative},
		enabled:  true,
	}
	for i, entry := range entries {
		tracks[i] = playlists.Track{
			Episode: catalog.Episode{Title: entry.Title, Duration: time.Duration(entry.DurationSeconds) * time.Second},
			Path:    path.Join("..", entry.Relative),
		}
		result.preserve = appendUnique(result.preserve, entry.Relative)
		result.audioPaths = appendUnique(result.audioPaths, entry.Relative)
		if _, isNew := newEntries[entry.Relative]; isNew {
			result.added = append(result.added, entry.Relative)
		} else {
			result.retained = append(result.retained, entry.Relative)
		}
	}
	result.playlist.Content = playlists.M3U(tracks)
	return result, nil
}

func existingManagedAudio(deviceRoot, relative string, files deviceport.DeviceFiles) (bool, error) {
	if !strings.HasPrefix(relative, "Podcasts/") {
		return false, nil
	}
	exists, info, err := inspectManagedFile(deviceRoot, relative, files)
	if err != nil {
		return false, fmt.Errorf("inspect managed Trash audio %q: %w", relative, err)
	}
	if exists && info.Size() == 0 {
		return false, fmt.Errorf("managed Trash audio %q is empty", relative)
	}
	return exists, nil
}

func existingManagedFile(deviceRoot, relative string, files deviceport.DeviceFiles) (bool, error) {
	exists, _, err := inspectManagedFile(deviceRoot, relative, files)
	if err != nil {
		return false, fmt.Errorf("inspect managed Trash file %q: %w", relative, err)
	}
	return exists, nil
}

func inspectManagedFile(deviceRoot, relative string, files deviceport.DeviceFiles) (bool, os.FileInfo, error) {
	fullPath, err := files.SafeDevicePath(deviceRoot, relative, false)
	if err != nil {
		return false, nil, err
	}
	info, err := os.Lstat(fullPath)
	if os.IsNotExist(err) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, nil, fmt.Errorf("not a regular file")
	}
	return true, info, nil
}

func titleAndDateFromManagedPath(relative string) (string, time.Time) {
	name := strings.TrimSuffix(filepath.Base(relative), filepath.Ext(relative))
	if marker := strings.LastIndex(name, " -- "); marker >= 0 {
		name = name[:marker]
	}
	if separator := strings.LastIndex(name, " - "); separator >= 0 {
		date, err := time.Parse("2006-01-02", name[separator+3:])
		if err == nil {
			return strings.TrimSpace(name[:separator]), date
		}
	}
	return strings.TrimSpace(name), time.Time{}
}
