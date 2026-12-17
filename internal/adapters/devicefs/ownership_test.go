package devicefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/HansMontana/podsync/internal/application/deviceport"
)

func TestApplyFilePlanRejectsUnmanagedMediaCollisionAndReplacesOwnedMedia(t *testing.T) {
	root := t.TempDir()
	relative := "Podcasts/feed-1/Episode - unknown-date -- 0123456789ab.mp3"
	source := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(source, []byte("new media"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := BuildFilePlan(nil, []FileCopy{{Source: source, Relative: relative}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("unmanaged media"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = ApplyFilePlan(context.Background(), root, plan)
	var collision *deviceport.UnmanagedMediaDestinationError
	if !errors.As(err, &collision) || collision.Relative != relative {
		t.Fatalf("ApplyFilePlan() error = %v, want unmanaged-media conflict at %q", err, relative)
	}
	if content, err := os.ReadFile(destination); err != nil || string(content) != "unmanaged media" {
		t.Fatalf("unmanaged media after rejected copy = %q, read error = %v", content, err)
	}

	ownedPlan, err := BuildFilePlan([]string{relative}, []FileCopy{{Source: source, Relative: relative}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyFilePlan(context.Background(), root, ownedPlan); err != nil {
		t.Fatalf("ApplyFilePlan() rejected replacement of previously managed media: %v", err)
	}
	if content, err := os.ReadFile(destination); err != nil || string(content) != "new media" {
		t.Fatalf("managed media replacement = %q, read error = %v", content, err)
	}

	lateRelative := "Podcasts/feed-1/Late episode - unknown-date -- fedcba987654.mp3"
	latePlan, err := BuildFilePlan(nil, []FileCopy{{Source: source, Relative: lateRelative}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	lateDestination := filepath.Join(root, filepath.FromSlash(lateRelative))
	latePlan.VerifyDevice = func() error {
		return os.WriteFile(lateDestination, []byte("late unmanaged media"), 0o644)
	}
	err = ApplyFilePlan(context.Background(), root, latePlan)
	if !errors.As(err, &collision) || collision.Relative != lateRelative || collision.BeforeMutation {
		t.Fatalf("late ApplyFilePlan() error = %v, want commit-time unmanaged conflict at %q", err, lateRelative)
	}
	if content, err := os.ReadFile(lateDestination); err != nil || string(content) != "late unmanaged media" {
		t.Fatalf("late unmanaged media after rejected copy = %q, read error = %v", content, err)
	}
}
