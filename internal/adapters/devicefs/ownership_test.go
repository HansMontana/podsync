package devicefs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	if !errors.As(err, &collision) || collision.Relative != lateRelative {
		t.Fatalf("late ApplyFilePlan() error = %v, want commit-time unmanaged conflict at %q", err, lateRelative)
	}
	if content, err := os.ReadFile(lateDestination); err != nil || string(content) != "late unmanaged media" {
		t.Fatalf("late unmanaged media after rejected copy = %q, read error = %v", content, err)
	}
	entries, err := os.ReadDir(filepath.Dir(lateDestination))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".podsync-") {
			t.Fatalf("failed publication left temporary device file %q", entry.Name())
		}
	}
}

func TestInstallNewFilePreservesDestinationSubstitutedBeforeAtomicPublication(t *testing.T) {
	for _, failAfterSubstitution := range []bool{false, true} {
		name := "publication"
		if failAfterSubstitution {
			name = "failure cleanup"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			relative := "Podcasts/feed-1/episode.mp3"
			destination := filepath.Join(root, filepath.FromSlash(relative))
			if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
				t.Fatal(err)
			}
			temporary := filepath.Join(root, "complete.tmp")
			if err := os.WriteFile(temporary, []byte("podsync media"), 0o644); err != nil {
				t.Fatal(err)
			}
			injected := errors.New("injected publication failure")
			unrelated := []byte("substituted user file")
			err := installNewFileWith(temporary, destination, relative, func() error {
				if _, err := os.Lstat(destination); err == nil {
					if err := os.Remove(destination); err != nil {
						return err
					}
				} else if !os.IsNotExist(err) {
					return err
				}
				if err := os.WriteFile(destination, unrelated, 0o644); err != nil {
					return err
				}
				if failAfterSubstitution {
					return injected
				}
				return nil
			})
			if failAfterSubstitution {
				if !errors.Is(err, injected) {
					t.Fatalf("installNewFileWith() error = %v, want injected failure", err)
				}
			} else {
				var collision *deviceport.UnmanagedMediaDestinationError
				if !errors.As(err, &collision) || collision.Relative != relative {
					t.Fatalf("installNewFileWith() error = %v, want collision at %q", err, relative)
				}
			}
			if content, readErr := os.ReadFile(destination); readErr != nil || !bytes.Equal(content, unrelated) {
				t.Fatalf("substituted destination = %q, read error = %v", content, readErr)
			}
		})
	}
}
