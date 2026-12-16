package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/media"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/curation"
)

func TestUpdatePreservesAmbiguousBriefingThroughMediaFailureAndRecovers(t *testing.T) {
	sharedAvailable := false
	otherAvailable := false
	failedMediaAvailable := false
	replacementRequests := 0
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/shared.xml":
			if !sharedAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, `<rss><channel><title>Shared</title><item><title>Recovered later partition</title><guid>shared-recovered</guid><enclosure url="%s/shared-recovered.mp3" type="audio/mpeg"/></item></channel></rss>`, server.URL)
		case "/other.xml":
			if !otherAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, `<rss><channel><title>Other</title><item><title>Recovered other source</title><guid>other-recovered</guid><enclosure url="%s/other-recovered.mp3" type="audio/mpeg"/></item></channel></rss>`, server.URL)
		case "/independent.xml":
			_, _ = fmt.Fprintf(w, `<rss><channel><title>Independent</title>
			<item><title>Failed acquisition</title><guid>independent-failed</guid><pubDate>Sat, 03 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/failed.mp3" type="audio/mpeg"/></item>
			<item><title>Replacement episode</title><guid>independent-replace</guid><pubDate>Fri, 02 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/replacement.ogg" type="audio/ogg"/></item>
			<item><title>Independent success</title><guid>independent-success</guid><pubDate>Thu, 01 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/success.mp3" type="audio/mpeg"/></item>
			</channel></rss>`, server.URL, server.URL, server.URL)
		case "/failed.mp3":
			if !failedMediaAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte("recovered audio"))
		case "/replacement.ogg":
			replacementRequests++
			w.Header().Set("Content-Type", "audio/ogg")
			_, _ = w.Write([]byte("replacement audio"))
		case "/success.mp3":
			_, _ = w.Write([]byte("independent audio"))
		case "/shared-recovered.mp3":
			_, _ = w.Write([]byte("shared audio"))
		case "/other-recovered.mp3":
			_, _ = w.Write([]byte("other audio"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := curation.Config{
		Sources: []curation.SourceFeed{
			{ID: "shared", URL: server.URL + "/shared.xml"},
			{ID: "independent", URL: server.URL + "/independent.xml"},
			{ID: "other", URL: server.URL + "/other.xml"},
		},
		Feeds: []curation.LogicalFeed{
			{ID: "first", Title: "First partition", Source: "shared", Order: curation.NewestFirst},
			{ID: "later", Title: "Later partition", Source: "shared", Order: curation.NewestFirst, Filter: curation.Filter{TitleContains: "later"}},
			{ID: "independent", Title: "Independent", Source: "independent", Order: curation.NewestFirst},
			{ID: "other", Title: "Other", Source: "other", Order: curation.NewestFirst},
		},
		Briefings: []curation.Briefing{{ID: "daily", Title: "Daily", Sections: []curation.BriefingSection{
			{Feed: "later", Order: curation.NewestFirst, Limit: 2},
			{Feed: "later", Order: curation.NewestFirst, Limit: 2},
			{Feed: "other", Order: curation.NewestFirst, Limit: 2},
			{Feed: "independent", Order: curation.NewestFirst, Limit: 3},
		}}},
		Trash: &curation.TrashConfig{Limit: 10},
	}
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device-config.toml")
	writeDeviceConfigFixture(t, configPath, cfg)
	installDeviceConfigForTest(t, root, configPath)

	resolver := media.Resolver{1: "first", 2: "independent"}
	replacementEpisode := catalog.Episode{
		FeedID: 2, GUID: "independent-replace", Title: "Replacement episode",
		PublishedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		Enclosure:   catalog.Enclosure{URL: server.URL + "/replacement.ogg", Type: "audio/ogg"},
	}
	replacementTarget := resolver.RelativePathFor(replacementEpisode)
	replacementPath := strings.TrimSuffix(replacementTarget, filepath.Ext(replacementTarget)) + ".mp3"
	previousPaths := []string{
		"Podcasts/first/previous-later-one.mp3",
		"Podcasts/first/previous-later-two.mp3",
		"Podcasts/independent/previous-independent.mp3",
		"Podcasts/other/previous-other.mp3",
		replacementPath,
	}
	unrelatedMedia := "Podcasts/unrelated/old.mp3"
	previousPlaylists := map[string][]byte{
		"Playlists/Later partition.m3u8": []byte("#EXTM3U\n#EXTINF:60,Previous later partition\n../Podcasts/first/previous-later-one.mp3\n"),
		"Playlists/Other.m3u8":           []byte("#EXTM3U\n#EXTINF:60,Previous other source\n../Podcasts/other/previous-other.mp3\n"),
		"Playlists/Daily.m3u8": []byte("#EXTM3U\n" +
			"#EXTINF:60,Previous later one\n../Podcasts/first/previous-later-one.mp3\n" +
			"#EXTINF:60,Previous later two\n../Podcasts/first/previous-later-two.mp3\n" +
			"#EXTINF:60,Repeated later one\n../Podcasts/first/previous-later-one.mp3\n" +
			"#EXTINF:60,Previous other source\n../Podcasts/other/previous-other.mp3\n" +
			"#EXTINF:60,Previous independent\n../Podcasts/independent/previous-independent.mp3\n" +
			"#EXTINF:60,Replacement episode\n../" + replacementPath + "\n" +
			"#EXTINF:60,Unrelated managed media\n../" + unrelatedMedia + "\n" +
			"#EXTINF:60,Unowned media\n../Podcasts/first/unowned.mp3\n" +
			"#EXTINF:60,Traversal media\n../Podcasts/../outside.mp3\n" +
			"#EXTINF:60,Invalid relative media\nPodcasts/first/previous-later-one.mp3\n"),
	}
	for _, relative := range append(append([]string(nil), previousPaths...), "Podcasts/first/unowned.mp3", unrelatedMedia) {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		content := []byte("previous managed audio")
		if relative == replacementPath {
			content = []byte("old replacement audio")
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for relative, content := range previousPlaylists {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	managed := append([]string(nil), previousPaths...)
	managed = append(managed, unrelatedMedia)
	for relative := range previousPlaylists {
		managed = append(managed, relative)
	}
	layout := devicefs.Layout{Root: root}
	if err := os.WriteFile(layout.ManifestPath(), []byte(manifestContent(managed)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := layout.SaveMediaSignatures(map[string]string{replacementPath: "old-media-signature"}); err != nil {
		t.Fatal(err)
	}
	// The old managed files were written while "first" owned the shared
	// source's physical directory. Reordering the logical feeds changes the
	// current owner before the failed refresh.
	cfg.Feeds[0], cfg.Feeds[1] = cfg.Feeds[1], cfg.Feeds[0]
	writeDeviceConfigFixture(t, configPath, cfg)
	installDeviceConfigForTest(t, root, configPath)
	installedConfig, configErr := tomlconfig.Load(layout.ConfigPath())
	if configErr != nil || installedConfig.Feeds[0].ID != "later" {
		t.Fatalf("installed config order = %+v, error %v; want later partition first", installedConfig.Feeds, configErr)
	}
	settings := hostconfig.Default()
	settings.Cache.MaxSizeMiB = 0
	update := func() error {
		return runWithSettings([]string{"update", "-device-root", root}, server.Client(), settings)
	}

	err := update()
	if err == nil || commandExitCode(err) != 2 || !strings.Contains(err.Error(), "refresh feed") {
		t.Fatalf("mixed-failure update error = %v, want partial feed and media failures", err)
	}
	gotBriefing, err := os.ReadFile(filepath.Join(root, "Playlists", "Daily.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(gotBriefing), "Unowned media") || strings.Contains(string(gotBriefing), "unowned.mp3") {
		t.Fatalf("preserved briefing adopted unowned media: %q", gotBriefing)
	}
	for _, want := range []string{
		"Previous later one", "Previous later two", "Repeated later one", "Previous other source", "Previous independent", "Replacement episode",
	} {
		if !strings.Contains(string(gotBriefing), want) {
			t.Errorf("preserved briefing omitted %q: %q", want, gotBriefing)
		}
	}
	if strings.Count(string(gotBriefing), "previous-later-one.mp3") != 2 {
		t.Fatalf("repeated section track count = %d, want 2: %q", strings.Count(string(gotBriefing), "previous-later-one.mp3"), gotBriefing)
	}
	gotIndividual, err := os.ReadFile(filepath.Join(root, "Playlists", "Later partition.m3u8"))
	if err != nil || !strings.Contains(string(gotIndividual), "Previous later partition") || !strings.Contains(string(gotIndividual), "../Podcasts/first/previous-later-one.mp3") {
		t.Fatalf("individual later-partition playlist was not preserved: %q, error %v", gotIndividual, err)
	}
	expectedBriefing := strings.Replace(string(previousPlaylists["Playlists/Daily.m3u8"]),
		"#EXTINF:60,Unrelated managed media\n../"+unrelatedMedia+"\n"+
			"#EXTINF:60,Unowned media\n../Podcasts/first/unowned.mp3\n"+
			"#EXTINF:60,Traversal media\n../Podcasts/../outside.mp3\n"+
			"#EXTINF:60,Invalid relative media\nPodcasts/first/previous-later-one.mp3\n", "", 1)
	if string(gotBriefing) != expectedBriefing {
		t.Fatalf("preserved briefing sequence = %q, want validated prior sequence %q", gotBriefing, expectedBriefing)
	}
	for _, relative := range previousPaths {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative))); err != nil {
			t.Errorf("previous managed media %q was not retained: %v", relative, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(replacementPath))); err != nil || string(data) != "old replacement audio" {
		t.Errorf("original protected media = %q, error %v; want old audio at the preserved path", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(replacementTarget))); err != nil || string(data) != "replacement audio" {
		t.Errorf("replacement media = %q, error %v; want new audio at %q", data, err, replacementTarget)
	}
	if replacementRequests != 1 {
		t.Fatalf("replacement media requests = %d, want one successful replacement", replacementRequests)
	}
	if data, err := os.ReadFile(filepath.Join(root, "Playlists", "Independent.m3u8")); err != nil || !strings.Contains(string(data), "Independent success") || strings.Contains(string(data), "Failed acquisition") {
		t.Errorf("independent playlist did not retain successful sync while omitting failed media: %q, error %v", data, err)
	}
	manifest, err := os.ReadFile(layout.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, relative := range previousPaths {
		if !strings.Contains(string(manifest), relative) {
			t.Errorf("managed manifest lost retained media %q: %q", relative, manifest)
		}
	}
	if !strings.Contains(string(manifest), replacementTarget) || strings.Count(string(manifest), replacementPath+"\n") != 1 || strings.Count(string(manifest), replacementTarget+"\n") != 1 {
		t.Fatalf("manifest does not own original and replacement exactly once: %q", manifest)
	}
	if strings.Contains(string(manifest), "unowned.mp3") {
		t.Fatalf("managed manifest retained unowned media: %q", manifest)
	}
	signatures, err := layout.LoadMediaSignatures()
	if err != nil {
		t.Fatal(err)
	}
	if signatures[replacementPath] != "old-media-signature" {
		t.Fatalf("preserved original signature = %q, want its prior signature", signatures[replacementPath])
	}
	if signatures[replacementTarget] != expectedDeliverySignature(replacementEpisode) {
		t.Fatalf("replacement signature = %q, want current delivery signature %q", signatures[replacementTarget], expectedDeliverySignature(replacementEpisode))
	}
	secondErr := update()
	if secondErr == nil || commandExitCode(secondErr) != 2 || !strings.Contains(secondErr.Error(), "refresh feed") {
		t.Fatalf("second unavailable-source update error = %v, want partial feed failure", secondErr)
	}
	secondBriefing, err := os.ReadFile(filepath.Join(root, "Playlists", "Daily.m3u8"))
	if err != nil || string(secondBriefing) != expectedBriefing {
		t.Fatalf("briefing after second failed-source update = %q, error %v; want preserved sequence %q", secondBriefing, err, expectedBriefing)
	}
	secondManifest, err := os.ReadFile(layout.ManifestPath())
	if err != nil || strings.Count(string(secondManifest), replacementPath+"\n") != 1 || strings.Count(string(secondManifest), replacementTarget+"\n") != 1 {
		t.Fatalf("ownership after second failed-source update = %q, error %v", secondManifest, err)
	}
	secondSignatures, err := layout.LoadMediaSignatures()
	if err != nil || secondSignatures[replacementPath] != "old-media-signature" || secondSignatures[replacementTarget] != expectedDeliverySignature(replacementEpisode) {
		t.Fatalf("signatures after second failed-source update = %v, error %v", secondSignatures, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(replacementPath))); err != nil || string(data) != "old replacement audio" {
		t.Fatalf("original media after second failed-source update = %q, error %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(replacementTarget))); err != nil || string(data) != "replacement audio" {
		t.Fatalf("replacement media after second failed-source update = %q, error %v", data, err)
	}
	trashPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "Trash.m3u8"))
	if err != nil || strings.Contains(string(trashPlaylist), replacementPath) || strings.Contains(string(trashPlaylist), replacementTarget) {
		t.Fatalf("protected replacement paths entered Trash playlist: %q, error %v", trashPlaylist, err)
	}
	trashState, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range trashState.Entries {
		if entry.Relative == replacementPath || entry.Relative == replacementTarget {
			t.Fatalf("protected replacement entered Trash state: %+v", entry)
		}
	}
	if replacementRequests != 1 {
		t.Fatalf("second failed-source update reacquired replacement media: requests = %d, manifest %q, signatures %v", replacementRequests, secondManifest, secondSignatures)
	}

	sharedAvailable = true
	otherAvailable = true
	failedMediaAvailable = true
	if err := update(); err != nil {
		t.Fatalf("subsequent successful update did not recover: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(replacementPath))); !os.IsNotExist(err) {
		t.Fatalf("obsolete original path remains after source recovery: %v", err)
	}
	finalManifest, err := os.ReadFile(layout.ManifestPath())
	if err != nil || strings.Contains(string(finalManifest), replacementPath) || strings.Count(string(finalManifest), replacementTarget+"\n") != 1 {
		t.Fatalf("manifest after successful source recovery = %q, error %v", finalManifest, err)
	}
	finalSignatures, err := layout.LoadMediaSignatures()
	if err != nil || finalSignatures[replacementPath] != "" || finalSignatures[replacementTarget] != expectedDeliverySignature(replacementEpisode) {
		t.Fatalf("signatures after successful source recovery = %v, error %v", finalSignatures, err)
	}
	finalTrash, err := layout.LoadTrashState()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range finalTrash.Entries {
		if entry.Relative == replacementPath || entry.Relative == replacementTarget {
			t.Fatalf("active replacement media entered Trash after recovery: %+v", entry)
		}
	}
	if replacementRequests != 1 {
		t.Fatalf("successful recovery redownloaded already replaced media: requests = %d", replacementRequests)
	}
	recovered, err := os.ReadFile(filepath.Join(root, "Playlists", "Daily.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(recovered), "#EXTINF:0,Recovered later partition\n") != 2 || !strings.Contains(string(recovered), "Failed acquisition") || !strings.Contains(string(recovered), "Recovered other source") {
		t.Fatalf("briefing did not resume normal generation after recovery: %q", recovered)
	}
}

func expectedDeliverySignature(episode catalog.Episode) string {
	value := fmt.Sprintf("%s\x00%s\x00%d", episode.Enclosure.URL, episode.Enclosure.Type, episode.Enclosure.Length)
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func TestUpdatePreservesInterleavedRepeatedUnavailableSections(t *testing.T) {
	failedMediaAvailable := false
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.xml":
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
		case "/b.xml":
			_, _ = fmt.Fprintf(w, `<rss><channel><title>B</title>
			<item><title>B acquisition failure</title><guid>b-failed</guid><pubDate>Sat, 03 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/b-failed.mp3" type="audio/mpeg"/></item>
			<item><title>B successful update</title><guid>b-success</guid><pubDate>Fri, 02 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/b-success.mp3" type="audio/mpeg"/></item>
			</channel></rss>`, server.URL, server.URL)
		case "/c.xml":
			_, _ = fmt.Fprintf(w, `<rss><channel><title>C</title><item><title>C successful update</title><guid>c-current</guid><pubDate>Sat, 03 Jan 2026 00:00:00 GMT</pubDate><enclosure url="%s/c-current.mp3" type="audio/mpeg"/></item></channel></rss>`, server.URL)
		case "/b-failed.mp3":
			if !failedMediaAvailable {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte("recovered B media"))
		case "/b-success.mp3":
			_, _ = w.Write([]byte("successful B media"))
		case "/c-current.mp3":
			_, _ = w.Write([]byte("successful C media"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := curation.Config{
		Sources: []curation.SourceFeed{
			{ID: "a", URL: server.URL + "/a.xml"},
			{ID: "b", URL: server.URL + "/b.xml"},
			{ID: "c", URL: server.URL + "/c.xml"},
		},
		Feeds: []curation.LogicalFeed{
			{ID: "a", Title: "A", Source: "a", Order: curation.NewestFirst},
			{ID: "b", Title: "B", Source: "b", Order: curation.NewestFirst, Limit: 2},
			{ID: "c", Title: "C", Source: "c", Order: curation.NewestFirst, Limit: 1},
		},
		Briefings: []curation.Briefing{{ID: "daily", Title: "Daily", Sections: []curation.BriefingSection{
			{Feed: "a", Order: curation.NewestFirst, Limit: 5},
			{Feed: "b", Order: curation.NewestFirst, Limit: 2},
			{Feed: "a", Order: curation.NewestFirst, Limit: 5},
			{Feed: "c", Order: curation.NewestFirst, Limit: 1},
		}}},
	}
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "device-config.toml")
	writeDeviceConfigFixture(t, configPath, cfg)
	installDeviceConfigForTest(t, root, configPath)

	previousBriefing := "Playlists/Daily.m3u8"
	previousFeedPlaylist := "Playlists/A.m3u8"
	previousTracks := []string{
		"Podcasts/a/previous-a-before.mp3",
		"Podcasts/b/previous-b.mp3",
		"Podcasts/a/previous-a-after.mp3",
		"Podcasts/c/previous-c.mp3",
	}
	previousSequence := []string{previousTracks[0], previousTracks[1], previousTracks[2], previousTracks[0], previousTracks[3]}
	previousContent := []byte("#EXTM3U\n" +
		"#EXTINF:60,Old A before\n../" + previousSequence[0] + "\n" +
		"#EXTINF:60,Old B\n../" + previousSequence[1] + "\n" +
		"#EXTINF:60,Old A after\n../" + previousSequence[2] + "\n" +
		"#EXTINF:60,Repeated Old A before\n../" + previousSequence[3] + "\n" +
		"#EXTINF:60,Old C\n../" + previousSequence[4] + "\n")
	for _, relative := range previousTracks {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("previous playable media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for relative, content := range map[string][]byte{
		previousBriefing:     previousContent,
		previousFeedPlaylist: []byte("#EXTM3U\n#EXTINF:60,Old A before\n../" + previousTracks[0] + "\n"),
	} {
		fullPath := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	managed := append([]string(nil), previousTracks...)
	managed = append(managed, previousBriefing, previousFeedPlaylist)
	layout := devicefs.Layout{Root: root}
	if err := os.WriteFile(layout.ManifestPath(), []byte(manifestContent(managed)), 0o644); err != nil {
		t.Fatal(err)
	}
	update := func() error {
		return runWithHTTPClient([]string{"update", "-device-root", root}, server.Client())
	}

	err := update()
	if err == nil || commandExitCode(err) != 2 {
		t.Fatalf("mixed refresh and acquisition update error = %v, want partial completion", err)
	}
	briefing, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(previousBriefing)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(briefing), "previous-a-before.mp3") != 2 {
		t.Fatalf("repeated track count = %d, want two occurrences in prior order: %q", strings.Count(string(briefing), "previous-a-before.mp3"), briefing)
	}
	if string(briefing) != string(previousContent) {
		t.Fatalf("interleaved repeated briefing = %q, want exact previous playable order %q", briefing, previousContent)
	}
	for _, relative := range previousTracks {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative))); err != nil {
			t.Errorf("previous track %q was not retained: %v", relative, err)
		}
	}
	bPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "B.m3u8"))
	if err != nil || !strings.Contains(string(bPlaylist), "B successful update") || strings.Contains(string(bPlaylist), "B acquisition failure") {
		t.Errorf("healthy source B did not keep its successful acquisition: %q, error %v", bPlaylist, err)
	}
	cPlaylist, err := os.ReadFile(filepath.Join(root, "Playlists", "C.m3u8"))
	if err != nil || !strings.Contains(string(cPlaylist), "C successful update") {
		t.Errorf("independent healthy source C did not synchronize: %q, error %v", cPlaylist, err)
	}
	manifest, err := os.ReadFile(layout.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, relative := range previousTracks {
		if !strings.Contains(string(manifest), relative) {
			t.Errorf("manifest lost preserved prior track %q: %q", relative, manifest)
		}
	}
	if strings.Count(string(briefing), "previous-a-before.mp3") != 2 || strings.Count(string(briefing), "previous-a-after.mp3") != 1 {
		t.Fatalf("repeated A sections did not retain the prior repeated sequence: %q", briefing)
	}
}
