package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestSequentialSyncsUseDeviceStateAcrossIsolatedHosts(t *testing.T) {
	restoreRuntime := setCommandRuntime(logging.New(io.Discard), io.Discard, true, nil, false)
	defer restoreRuntime()

	const (
		unicodeGUID = "unicode-oldest"
		playedGUID  = "played"
		unknownGUID = "unknown-playback"
		latestGUID  = "latest"
	)
	episodes := []twoHostEpisode{
		{guid: unicodeGUID, title: strings.Repeat("界", 180), published: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		{guid: playedGUID, title: "Played episode", published: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)},
		{guid: unknownGUID, title: "Unknown playback episode", published: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)},
		{guid: latestGUID, title: "Latest episode", published: time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)},
	}
	var feedRequests, mediaRequests atomic.Int64
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed.xml" {
			feedRequests.Add(1)
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = fmt.Fprint(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>News</title><link>https://example.com</link><description>News</description>`)
			for _, episode := range episodes {
				mediaURL := server.URL + "/media/" + episode.guid + ".mp3"
				mediaLength := len("device media: " + episode.guid)
				_, _ = fmt.Fprintf(w,
					`<item><title>%s</title><guid>%s</guid><pubDate>%s</pubDate><enclosure url="%s" type="audio/mpeg" length="%d"/></item>`,
					episode.title, episode.guid, episode.published.Format("Mon, 02 Jan 2006 15:04:05 GMT"), mediaURL, mediaLength)
			}
			_, _ = fmt.Fprint(w, `</channel></rss>`)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/media/") {
			mediaRequests.Add(1)
			guid := strings.TrimSuffix(path.Base(r.URL.Path), ".mp3")
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = fmt.Fprint(w, "device media: "+guid)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	deviceRoot := t.TempDir()
	layout := devicefs.Layout{Root: deviceRoot}
	hostA := newTwoHostSyncEnvironment(t, "host-a")
	hostASettings := hostA.installHostConfig(t, deviceRoot, 8)
	config := curation.Config{
		Sources: []curation.SourceFeed{{ID: "news", URL: server.URL + "/feed.xml"}},
		Feeds: []curation.LogicalFeed{{
			ID: "news", Title: "News", Source: "news", Order: curation.NewestFirst, UnplayedOnly: true,
		}},
		Briefings: []curation.Briefing{{
			ID: "daily", Title: "Daily", Sections: []curation.BriefingSection{{
				Feed: "news", Order: curation.OldestFirst, Limit: 10, UnplayedOnly: true,
			}},
		}},
		Trash: &curation.TrashConfig{Title: "Old Trash", Limit: 10},
	}
	deviceConfigPath := filepath.Join(hostA.root, "device-config.toml")
	writeDeviceConfigFixture(t, deviceConfigPath, config)
	client := server.Client()
	if err := runWithSettings([]string{"install-device-config", "-config", deviceConfigPath}, client, hostASettings); err != nil {
		t.Fatalf("host A could not install device configuration: %v", err)
	}
	if err := runWithSettings([]string{"update"}, client, hostASettings); err != nil {
		t.Fatalf("host A initial update failed: %v", err)
	}

	deviceConfig, err := os.ReadFile(layout.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(deviceConfig) == 0 {
		t.Fatal("host A installed an empty device configuration")
	}
	installedConfig, err := tomlconfig.Load(layout.ConfigPath())
	if err != nil || len(installedConfig.Sources) != 1 || len(installedConfig.Feeds) != 1 || len(installedConfig.Briefings) != 1 {
		t.Fatalf("installed device configuration = %+v, error %v", installedConfig, err)
	}
	initialCatalog := loadTwoHostCatalog(t, layout)
	if len(initialCatalog.Feeds) != 1 || len(initialCatalog.Episodes) != len(episodes) {
		t.Fatalf("host A device catalog = %d feeds, %d episodes; want 1 feed and %d episodes", len(initialCatalog.Feeds), len(initialCatalog.Episodes), len(episodes))
	}
	feedID := initialCatalog.Feeds[0].ID
	resolver := media.Resolver{feedID: "news"}
	episodePaths := make(map[string]string, len(initialCatalog.Episodes))
	for _, episode := range initialCatalog.Episodes {
		episodePaths[episode.GUID] = resolver.RelativePathFor(episode)
	}
	for _, fixture := range episodes {
		if episodePaths[fixture.guid] == "" {
			t.Fatalf("device catalog omitted episode GUID %q", fixture.guid)
		}
	}
	unicodePath := episodePaths[unicodeGUID]
	unicodeName := path.Base(unicodePath)
	if len(unicodeName) > 255 || !utf8.ValidString(unicodeName) {
		t.Fatalf("generated Unicode media filename has %d bytes or invalid UTF-8: %q", len(unicodeName), unicodeName)
	}
	committed, err := layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	signatures, err := layout.LoadMediaSignatures()
	if err != nil {
		t.Fatal(err)
	}
	for _, relative := range episodePaths {
		if !twoHostContains(committed, relative) {
			t.Errorf("host A did not commit media ownership for %q: %v", relative, committed)
		}
		if signatures[relative] == "" {
			t.Errorf("host A did not persist a delivery signature for %q", relative)
		}
	}
	for _, fixture := range episodes {
		assertTwoHostFileContains(t, filepath.Join(deviceRoot, filepath.FromSlash(episodePaths[fixture.guid])), "device media: "+fixture.guid)
	}
	for _, relative := range []string{"Playlists/News.m3u8", "Playlists/Daily.m3u8", "Playlists/Old Trash.m3u8"} {
		if !twoHostContains(committed, relative) {
			t.Errorf("host A did not commit playlist ownership for %q: %v", relative, committed)
		}
	}
	initialBriefing := readTwoHostPlaylist(t, deviceRoot, "Daily.m3u8")
	if got, want := twoHostPlaylistPaths(initialBriefing), []string{
		episodePaths[unicodeGUID], episodePaths[playedGUID], episodePaths[unknownGUID], episodePaths[latestGUID],
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("host A briefing order = %v, want %v", got, want)
	}
	if requests := feedRequests.Load(); requests == 0 {
		t.Fatal("host A update did not refresh the synthetic feed")
	}
	if requests := mediaRequests.Load(); requests != int64(len(episodes)) {
		t.Fatalf("host A media requests = %d, want %d", requests, len(episodes))
	}
	if cached := twoHostMediaFiles(t, hostA.cacheDirectory); cached == 0 {
		t.Fatalf("host A cache at %q contains no downloaded media", hostA.cacheDirectory)
	}
	if code, _, stderr := runCLIWithCapturedStreams(t, []string{"status"}); code != 0 {
		t.Fatalf("host A status failed with exit %d: %s", code, stderr)
	}
	assertTwoHostInvocationLog(t, hostA)

	playbackLogPath := filepath.Join(layout.TagCacheDirectory(), "playback.log")
	if err := os.MkdirAll(filepath.Dir(playbackLogPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(playbackLogPath, []byte(fmt.Sprintf("1767225600:100:100:/%s\n", episodePaths[playedGUID])), 0o644); err != nil {
		t.Fatal(err)
	}
	unmanagedPath := "Podcasts/news/User recording.mp3"
	unmanagedFile := filepath.Join(deviceRoot, filepath.FromSlash(unmanagedPath))
	if err := os.WriteFile(unmanagedFile, []byte("user-owned sentinel"), 0o644); err != nil {
		t.Fatal(err)
	}

	config.Trash.Title = "Recovered Trash"
	writeDeviceConfigFixture(t, deviceConfigPath, config)
	if err := runWithSettings([]string{"install-device-config", "-config", deviceConfigPath}, client, hostASettings); err != nil {
		t.Fatalf("host A could not install updated Trash configuration: %v", err)
	}
	updatedDeviceConfig, err := os.ReadFile(layout.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	blockedTrashPlaylist := filepath.Join(deviceRoot, "Playlists", "Recovered Trash.m3u8")
	if err := os.Mkdir(blockedTrashPlaylist, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runWithSettings([]string{"sync"}, client, hostASettings); err == nil || !strings.Contains(err.Error(), "Recovered Trash.m3u8") {
		t.Fatalf("host A interrupted sync error = %v, want the blocked Trash playlist destination", err)
	}
	pendingTrash, pendingExists, err := layout.LoadPendingTrashState()
	if err != nil || !pendingExists || pendingTrash.Playlist != "Playlists/Recovered Trash.m3u8" {
		t.Fatalf("host A interrupted sync pending Trash = %+v, exists %t, error %v", pendingTrash, pendingExists, err)
	}
	committedBeforeHandoff, _, err := layout.LoadCommittedTrashState()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range committedBeforeHandoff.Entries {
		if entry.Relative == episodePaths[playedGUID] {
			t.Fatalf("pending-only played entry already exists in committed Trash state: %+v", entry)
		}
	}
	// This fixed past timestamp cannot come from the normal time.Now-based rebuild.
	const pendingAdmission = "2000-01-02T03:04:05Z"
	wantAdmission, err := time.Parse(time.RFC3339, pendingAdmission)
	if err != nil {
		t.Fatal(err)
	}
	var foundPlayedEntry bool
	for index := range pendingTrash.Entries {
		if pendingTrash.Entries[index].Relative == episodePaths[playedGUID] {
			pendingTrash.Entries[index].EnteredAt = wantAdmission
			foundPlayedEntry = true
		}
	}
	if !foundPlayedEntry {
		t.Fatalf("device playback was not reflected in pending Trash ownership: %+v", pendingTrash.Entries)
	}
	if err := layout.SavePendingTrashState(pendingTrash); err != nil {
		t.Fatalf("persist distinctive pending Trash admission: %v", err)
	}
	pendingTrash, pendingExists, err = layout.LoadPendingTrashState()
	if err != nil || !pendingExists {
		t.Fatalf("reload distinctive pending Trash state: exists %t, error %v", pendingExists, err)
	}
	var persistedPendingAdmission time.Time
	for _, entry := range pendingTrash.Entries {
		if entry.Relative == episodePaths[playedGUID] {
			persistedPendingAdmission = entry.EnteredAt
		}
	}
	if !persistedPendingAdmission.Equal(wantAdmission) {
		t.Fatalf("device pending admission = %s, want distinctive value %s", persistedPendingAdmission, wantAdmission)
	}
	if err := os.Remove(blockedTrashPlaylist); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(hostA.root); err != nil {
		t.Fatalf("make host A configuration, cache, logs and temp unavailable: %v", err)
	}
	if _, err := os.Stat(hostA.root); !os.IsNotExist(err) {
		t.Fatalf("host A files remain available at %q, stat error %v", hostA.root, err)
	}

	hostB := newTwoHostSyncEnvironment(t, "host-b")
	hostBSettings := hostB.installHostConfig(t, deviceRoot, 16)
	assertTwoHostLocationsAreSeparate(t, hostA, hostB)
	if hostASettings.Cache.MaxSizeMiB == hostBSettings.Cache.MaxSizeMiB ||
		hostASettings.Temp.Directory == hostBSettings.Temp.Directory || hostASettings.Device.Root != hostBSettings.Device.Root {
		t.Fatalf("host settings do not represent distinct hosts sharing one device: A=%+v B=%+v", hostASettings, hostBSettings)
	}
	if err := os.MkdirAll(hostB.cacheDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(hostB.cacheDirectory); err != nil || len(entries) != 0 {
		t.Fatalf("host B cache before sync = %v, error %v; want an empty independent cache", entries, err)
	}
	catalogBeforeB := loadTwoHostCatalog(t, layout)
	feedRequestsBeforeB, mediaRequestsBeforeB := feedRequests.Load(), mediaRequests.Load()
	if err := runWithSettings([]string{"sync"}, client, hostBSettings); err != nil {
		t.Fatalf("host B could not recover and sync using only the shared device: %v", err)
	}
	deviceConfigAfterB, err := os.ReadFile(layout.ConfigPath())
	if err != nil || !bytes.Equal(deviceConfigAfterB, updatedDeviceConfig) {
		t.Fatalf("host B changed or lost device configuration: got %q, error %v, want %q", deviceConfigAfterB, err, updatedDeviceConfig)
	}
	if got := feedRequests.Load(); got != feedRequestsBeforeB {
		t.Fatalf("host B sync refreshed the feed: requests before=%d after=%d", feedRequestsBeforeB, got)
	}
	if got := mediaRequests.Load(); got != mediaRequestsBeforeB {
		t.Fatalf("host B reacquired media instead of reusing committed device files: requests before=%d after=%d", mediaRequestsBeforeB, got)
	}
	if got := loadTwoHostCatalog(t, layout); !reflect.DeepEqual(got, catalogBeforeB) || !reflect.DeepEqual(got, initialCatalog) {
		t.Fatalf("host B sync changed the device catalog: before=%+v initial=%+v after=%+v", catalogBeforeB, initialCatalog, got)
	}
	if _, exists, err := layout.LoadPendingTrashState(); err != nil || exists {
		t.Fatalf("host B did not clear recovered pending Trash state: exists=%t, error=%v", exists, err)
	}
	committedTrash, hasTrash, err := layout.LoadCommittedTrashState()
	if err != nil || !hasTrash || committedTrash.Playlist != "Playlists/Recovered Trash.m3u8" {
		t.Fatalf("host B committed Trash state = %+v, exists %t, error %v", committedTrash, hasTrash, err)
	}
	if !twoHostTrashContains(committedTrash.Entries, episodePaths[playedGUID]) {
		t.Fatalf("played episode is absent from recovered device Trash state: %+v", committedTrash.Entries)
	}
	var recoveredAdmission time.Time
	for _, entry := range committedTrash.Entries {
		if entry.Relative == episodePaths[playedGUID] {
			recoveredAdmission = entry.EnteredAt
		}
	}
	if !recoveredAdmission.Equal(wantAdmission) {
		t.Fatalf("host B recovered Trash admission = %s, want pending-only value %s", recoveredAdmission, wantAdmission)
	}
	recoveredTrashPlaylist := readTwoHostPlaylist(t, deviceRoot, "Recovered Trash.m3u8")
	if got, want := twoHostPlaylistPaths(recoveredTrashPlaylist), []string{episodePaths[playedGUID]}; !reflect.DeepEqual(got, want) {
		t.Fatalf("host B recovered Trash playlist membership = %v, want exactly the played episode %v", got, want)
	}

	newsPaths := twoHostPlaylistPaths(readTwoHostPlaylist(t, deviceRoot, "News.m3u8"))
	if want := []string{episodePaths[latestGUID], episodePaths[unknownGUID], episodePaths[unicodeGUID]}; !reflect.DeepEqual(newsPaths, want) {
		t.Fatalf("host B News playlist paths = %v, want played media excluded and unknown playback retained in newest-first order %v", newsPaths, want)
	}
	briefingPaths := twoHostPlaylistPaths(readTwoHostPlaylist(t, deviceRoot, "Daily.m3u8"))
	if want := []string{episodePaths[unicodeGUID], episodePaths[unknownGUID], episodePaths[latestGUID]}; !reflect.DeepEqual(briefingPaths, want) {
		t.Fatalf("host B Daily briefing paths = %v, want played media excluded in oldest-first section order %v", briefingPaths, want)
	}
	if _, err := os.Stat(filepath.Join(deviceRoot, filepath.FromSlash(unicodePath))); err != nil {
		t.Fatalf("bounded Unicode media path changed or disappeared on host B: %q: %v", unicodePath, err)
	}
	managedAfterB, err := layout.LoadCommittedManagedPaths()
	if err != nil {
		t.Fatal(err)
	}
	for _, relative := range episodePaths {
		if !twoHostContains(managedAfterB, relative) {
			t.Errorf("host B recovery dropped committed media ownership for %q: %v", relative, managedAfterB)
		}
	}
	if twoHostContains(managedAfterB, unmanagedPath) {
		t.Fatalf("host B adopted unmanaged sentinel path %q", unmanagedPath)
	}
	assertTwoHostFile(t, unmanagedFile, "user-owned sentinel")
	if _, err := os.Stat(blockedTrashPlaylist); err != nil {
		t.Fatalf("host B did not install the recovered Trash playlist: %v", err)
	}
	if cached := twoHostMediaFiles(t, hostB.cacheDirectory); cached != 0 {
		t.Fatalf("host B wrote %d cache media files despite reusing committed device media", cached)
	}
	if entries, err := os.ReadDir(hostB.tempDirectory); err != nil || len(entries) != 0 {
		t.Fatalf("host B temporary directory after sync = %v, error %v; want no staging residue", entries, err)
	}

	finalSignatures, err := layout.LoadMediaSignatures()
	if err != nil {
		t.Fatal(err)
	}
	for _, relative := range episodePaths {
		if finalSignatures[relative] != signatures[relative] {
			t.Errorf("device delivery signature for %q changed across hosts: A=%q B=%q", relative, signatures[relative], finalSignatures[relative])
		}
	}
	finalNews := readTwoHostPlaylist(t, deviceRoot, "News.m3u8")
	finalBriefing := readTwoHostPlaylist(t, deviceRoot, "Daily.m3u8")
	finalTrashPlaylist := readTwoHostPlaylist(t, deviceRoot, "Recovered Trash.m3u8")
	finalTrash := committedTrash
	if err := runWithSettings([]string{"sync"}, client, hostBSettings); err != nil {
		t.Fatalf("host B repeated sync failed: %v", err)
	}
	if got := feedRequests.Load(); got != feedRequestsBeforeB || mediaRequests.Load() != mediaRequestsBeforeB {
		t.Fatalf("host B repeated sync performed network acquisition: feed=%d media=%d, want %d/%d", got, mediaRequests.Load(), feedRequestsBeforeB, mediaRequestsBeforeB)
	}
	if got := readTwoHostPlaylist(t, deviceRoot, "News.m3u8"); !reflect.DeepEqual(got, finalNews) {
		t.Fatalf("host B repeated sync changed News playlist: got %q, want %q", got, finalNews)
	}
	if got := readTwoHostPlaylist(t, deviceRoot, "Daily.m3u8"); !reflect.DeepEqual(got, finalBriefing) {
		t.Fatalf("host B repeated sync changed Daily briefing: got %q, want %q", got, finalBriefing)
	}
	if got, exists, err := layout.LoadCommittedTrashState(); err != nil || !exists || !reflect.DeepEqual(got, finalTrash) {
		t.Fatalf("host B repeated sync changed committed Trash state: got=%+v exists=%t error=%v want=%+v", got, exists, err, finalTrash)
	}
	var repeatedAdmission time.Time
	for _, entry := range finalTrash.Entries {
		if entry.Relative == episodePaths[playedGUID] {
			repeatedAdmission = entry.EnteredAt
		}
	}
	if !repeatedAdmission.Equal(wantAdmission) {
		t.Fatalf("host B repeated sync changed recovered admission to %s, want %s", repeatedAdmission, wantAdmission)
	}
	if got := readTwoHostPlaylist(t, deviceRoot, "Recovered Trash.m3u8"); !reflect.DeepEqual(got, finalTrashPlaylist) {
		t.Fatalf("host B repeated sync changed recovered Trash playlist: got %q, want %q", got, finalTrashPlaylist)
	}
	assertTwoHostFile(t, unmanagedFile, "user-owned sentinel")

	code, _, stderr := runCLIWithCapturedStreams(t, []string{"status"})
	if code != 0 || !strings.Contains(stderr, "Episodes: 4") || !strings.Contains(stderr, "Played: 1") {
		t.Fatalf("host B status did not load device catalog and playback evidence (exit %d): %s", code, stderr)
	}
	assertTwoHostInvocationLog(t, hostB)
	if _, err := os.Stat(hostA.root); !os.IsNotExist(err) {
		t.Fatalf("host B run recreated or accessed host A root %q: %v", hostA.root, err)
	}
}
