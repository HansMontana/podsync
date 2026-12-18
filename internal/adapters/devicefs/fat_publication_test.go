package devicefs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/HansMontana/podsync/internal/application/deviceport"
)

// TestMountedFATPublication is an opt-in integration check for a disposable,
// already-mounted FAT-family filesystem. It never mounts or formats storage.
func TestMountedFATPublication(t *testing.T) {
	root := os.Getenv("PODSYNC_FAT_TEST_ROOT")
	if root == "" {
		t.Skip("set PODSYNC_FAT_TEST_ROOT to a disposable mounted FAT filesystem")
	}
	label := os.Getenv("PODSYNC_FAT_TEST_LABEL")
	if label == "" {
		t.Fatal("set PODSYNC_FAT_TEST_LABEL to the verified filesystem type, such as FAT32 or exFAT")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		t.Fatalf("test root %q is not an accessible directory: %v", root, err)
	}
	t.Logf("testing caller-verified %s mount at %s", label, root)

	deviceRoot, err := os.MkdirTemp(root, ".podsync-fat-validation-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(deviceRoot); err != nil {
			t.Errorf("remove FAT validation files: %v", err)
		}
	})
	mediaDirectory := filepath.Join(deviceRoot, "Podcasts", "feed-1")
	if err := os.MkdirAll(mediaDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	relative := "Podcasts/feed-1/published.ogg"
	destination := filepath.Join(deviceRoot, filepath.FromSlash(relative))

	firstTemporary := writeMountedTempFile(t, mediaDirectory, "complete media")
	if err := installNewFile(firstTemporary, destination, relative); err != nil {
		t.Fatalf("no-replace publication failed on %s: %v", label, err)
	}
	if content, err := os.ReadFile(destination); err != nil || string(content) != "complete media" {
		t.Fatalf("published content = %q, read error = %v", content, err)
	}

	secondTemporary := writeMountedTempFile(t, mediaDirectory, "replacement media")
	err = installNewFile(secondTemporary, destination, relative)
	var collision *deviceport.UnmanagedMediaDestinationError
	if !errors.As(err, &collision) || collision.Relative != relative {
		t.Fatalf("publication collision = %v, want refusal at %q", err, relative)
	}
	if content, err := os.ReadFile(destination); err != nil || string(content) != "complete media" {
		t.Fatalf("collision changed existing file to %q, read error = %v", content, err)
	}
	if _, err := os.Stat(secondTemporary); err != nil {
		t.Fatalf("failed no-replace publication consumed its temporary source: %v", err)
	}

	caseVariant := "Podcasts/feed-1/" + strings.ToUpper(filepath.Base(relative))
	caseTemporary := writeMountedTempFile(t, mediaDirectory, "case-variant replacement")
	err = installNewFile(caseTemporary, filepath.Join(deviceRoot, filepath.FromSlash(caseVariant)), caseVariant)
	if !errors.As(err, &collision) || collision.Relative != caseVariant {
		t.Fatalf("case-insensitive atomic publication collision = %v, want refusal at %q", err, caseVariant)
	}
	if content, err := os.ReadFile(destination); err != nil || string(content) != "complete media" {
		t.Fatalf("case-insensitive collision changed original content to %q, read error %v", content, err)
	}
	if _, err := os.Stat(caseTemporary); err != nil {
		t.Fatalf("case-insensitive collision consumed staged source: %v", err)
	}

	applicationTemporary := writeMountedTempFile(t, mediaDirectory, "application case-variant replacement")
	casePlan, err := BuildFilePlan(nil, []FileCopy{{Source: applicationTemporary, Relative: caseVariant}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = ApplyFilePlan(context.Background(), deviceRoot, casePlan)
	if !errors.As(err, &collision) || collision.Relative != caseVariant {
		t.Fatalf("ApplyFilePlan case-insensitive collision = %v, want refusal at %q", err, caseVariant)
	}
	if content, err := os.ReadFile(destination); err != nil || string(content) != "complete media" {
		t.Fatalf("application case-insensitive collision changed original content to %q, read error %v", content, err)
	}
	if _, err := os.Stat(applicationTemporary); err != nil {
		t.Fatalf("application collision consumed staged source: %v", err)
	}
	validateMountedLongUnicodeComponents(t, deviceRoot, mediaDirectory)

	reservationPath := filepath.Join(mediaDirectory, "exclusive-create.txt")
	reservation, err := os.OpenFile(reservationPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("exclusive create on %s: %v", label, err)
	}
	if _, err := reservation.WriteString("first writer"); err != nil {
		_ = reservation.Close()
		t.Fatal(err)
	}
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	if duplicate, err := os.OpenFile(reservationPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		_ = duplicate.Close()
		t.Fatal("exclusive create accepted an existing destination")
	} else if !os.IsExist(err) {
		t.Fatalf("second exclusive create error = %v, want EEXIST", err)
	}
	if content, err := os.ReadFile(reservationPath); err != nil || string(content) != "first writer" {
		t.Fatalf("exclusive-create collision changed %q to %q, read error = %v", reservationPath, content, err)
	}

	if err := syncMountedDirectory(t, mediaDirectory); err != nil {
		t.Fatalf("directory synchronization on %s: %v", label, err)
	}

	layout := Layout{Root: deviceRoot}
	if err := layout.SaveCommittedManagedPaths([]string{relative}); err != nil {
		t.Fatalf("persist committed ownership on %s: %v", label, err)
	}
	command := exec.Command(os.Args[0], "-test.run=^TestMountedFATPublicationInterruptionChild$")
	command.Env = append(os.Environ(), "PODSYNC_FAT_INTERRUPTION_CHILD="+deviceRoot)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("interruption child failed: %v\n%s", err, output)
	}
	pendingRelative := "Podcasts/feed-1/interrupted.ogg"
	pendingDestination := filepath.Join(deviceRoot, filepath.FromSlash(pendingRelative))
	if content, err := os.ReadFile(pendingDestination); err != nil || string(content) != "published before ownership checkpoint" {
		t.Fatalf("child-published media = %q, read error = %v", content, err)
	}
	if err := layout.SavePendingManagedPaths([]string{pendingRelative}); err != nil {
		t.Fatalf("write legacy pending intent on %s: %v", label, err)
	}
	managed, err := layout.LoadManagedPaths()
	if err != nil || len(managed) != 1 || managed[0] != relative {
		t.Fatalf("committed ownership after simulated interruption = %v, error %v", managed, err)
	}
	plan, err := BuildFilePlan(managed, []FileCopy{{Source: firstTemporary, Relative: pendingRelative}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = ApplyFilePlan(context.Background(), deviceRoot, plan)
	if !errors.As(err, &collision) || collision.Relative != pendingRelative {
		t.Fatalf("retry at pending-only path = %v, want unmanaged collision", err)
	}
	if content, err := os.ReadFile(pendingDestination); err != nil || string(content) != "published before ownership checkpoint" {
		t.Fatalf("pending-only file changed to %q, read error = %v", content, err)
	}

	if err := layout.SaveMediaSignatures(map[string]string{relative: strings.Repeat("a", 64)}); err != nil {
		t.Fatalf("persist delivery signature on %s: %v", label, err)
	}
	if loaded, err := layout.LoadMediaSignatures(); err != nil || loaded[relative] != strings.Repeat("a", 64) {
		t.Fatalf("reopened signature = %v, error %v", loaded, err)
	}
	t.Logf("%s: exclusive create, no-replace publication, 255-byte Unicode media/playlist components, collision preservation, legacy-pending refusal, and file state writes passed", label)
}

func validateMountedLongUnicodeComponents(t *testing.T, deviceRoot, mediaDirectory string) {
	t.Helper()
	mediaName := strings.Repeat("é", 124) + "abc.mp3"
	if len(mediaName) != 255 {
		t.Fatalf("Unicode media fixture length = %d bytes, want 255", len(mediaName))
	}
	mediaRelative := "Podcasts/feed-1/" + mediaName
	mediaDestination := filepath.Join(deviceRoot, filepath.FromSlash(mediaRelative))
	mediaTemporary := writeMountedTempFile(t, mediaDirectory, "255-byte Unicode media")
	mediaPlan, err := BuildFilePlan(nil, []FileCopy{{Source: mediaTemporary, Relative: mediaRelative}}, nil, nil)
	if err != nil {
		t.Fatalf("build 255-byte Unicode media plan: %v", err)
	}
	if err := ApplyFilePlan(context.Background(), deviceRoot, mediaPlan); err != nil {
		t.Fatalf("publish 255-byte Unicode media component: %v", err)
	}
	if content, err := os.ReadFile(mediaDestination); err != nil || string(content) != "255-byte Unicode media" {
		t.Fatalf("reopen 255-byte Unicode media = %q, error %v", content, err)
	}

	collisionTemporary := writeMountedTempFile(t, mediaDirectory, "must not replace Unicode media")
	collisionPlan, err := BuildFilePlan(nil, []FileCopy{{Source: collisionTemporary, Relative: mediaRelative}}, nil, nil)
	if err != nil {
		t.Fatalf("build Unicode media collision plan: %v", err)
	}
	err = ApplyFilePlan(context.Background(), deviceRoot, collisionPlan)
	var collision *deviceport.UnmanagedMediaDestinationError
	if !errors.As(err, &collision) || collision.Relative != mediaRelative {
		t.Fatalf("255-byte Unicode media collision = %v, want no-replace refusal", err)
	}
	if content, err := os.ReadFile(mediaDestination); err != nil || string(content) != "255-byte Unicode media" {
		t.Fatalf("Unicode media after collision = %q, error %v", content, err)
	}

	playlistName := strings.Repeat("é", 124) + "ab.m3u8"
	if len(playlistName) != 255 {
		t.Fatalf("Unicode playlist fixture length = %d bytes, want 255", len(playlistName))
	}
	playlistRelative := "Playlists/" + playlistName
	playlistContent := []byte("#EXTM3U\n#EXTINF:0,Unicode episode\n../" + mediaRelative + "\n")
	playlistPlan, err := BuildFilePlan(nil, nil, []PlaylistFile{{Relative: playlistRelative, Content: playlistContent}}, nil)
	if err != nil {
		t.Fatalf("build 255-byte Unicode playlist plan: %v", err)
	}
	if err := ApplyFilePlan(context.Background(), deviceRoot, playlistPlan); err != nil {
		t.Fatalf("publish 255-byte Unicode playlist component: %v", err)
	}
	playlistPath := filepath.Join(deviceRoot, filepath.FromSlash(playlistRelative))
	if content, err := os.ReadFile(playlistPath); err != nil || string(content) != string(playlistContent) {
		t.Fatalf("reopen 255-byte Unicode playlist = %q, error %v", content, err)
	}
}

func TestMountedFATPublicationInterruptionChild(t *testing.T) {
	root := os.Getenv("PODSYNC_FAT_INTERRUPTION_CHILD")
	if root == "" {
		return
	}
	relative := "Podcasts/feed-1/interrupted.ogg"
	destination := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	temporary := writeMountedTempFile(t, filepath.Dir(destination), "published before ownership checkpoint")
	if err := installNewFile(temporary, destination, relative); err != nil {
		t.Fatal(err)
	}
	if err := syncMountedDirectory(t, filepath.Dir(destination)); err != nil {
		t.Fatal(err)
	}
	// Returning without recording this path models termination after publication
	// but before the committed-manifest checkpoint.
}

func writeMountedTempFile(t *testing.T, directory, content string) string {
	t.Helper()
	file, err := os.CreateTemp(directory, ".podsync-fat-validation-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return name
}

func syncMountedDirectory(t *testing.T, path string) error {
	t.Helper()
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	err = directory.Sync()
	closeErr := directory.Close()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		t.Logf("directory sync unsupported on mounted test filesystem: %v", err)
		err = nil
	}
	if err != nil {
		return err
	}
	return closeErr
}
