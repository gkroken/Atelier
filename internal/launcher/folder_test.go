package launcher

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/gkroken/Atelier/internal/ide"
)

// The folder reaches the IDE as ATELIER_FOLDER, and the session and row keep it; a
// path that leaves the home is refused before anything is created.
func TestStartInAFolder(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	l := newLauncherWith(be, st)
	def, _ := ideServer(t, 200)
	s, err := l.StartWith(context.Background(), alice, def, StartOptions{Folder: "~/projects/thesis/"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(be.specs[s.ContainerID].Env, "ATELIER_FOLDER=/home/alice/projects/thesis") {
		t.Errorf("env %v", be.specs[s.ContainerID].Env)
	}
	if r, _ := liveRecord(t, st, s.ID); s.Folder != "projects/thesis" || r.Folder != "projects/thesis" {
		t.Errorf("session %q, row %q", s.Folder, r.Folder)
	}
	n := len(be.specs)
	for _, f := range []string{"../bob", "projects/../../bob", "a\nb"} {
		if _, err := l.StartWith(context.Background(), alice, def, StartOptions{Folder: f}); !errors.Is(err, ide.ErrFolder) {
			t.Errorf("folder %q: %v", f, err)
		}
	}
	if len(be.specs) != n {
		t.Error("a container was created for a refused folder")
	}
}

// An IDE that exits with ide.ExitNoFolder is ErrNoFolder: at start the container is
// removed; at resume the session stays suspended, nothing lost.
func TestMissingFolder(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	l := newLauncherWith(be, st)
	def, _ := ideServer(t, 200)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	be.exitCode = ide.ExitNoFolder
	if _, err := l.StartWith(context.Background(), alice, def, StartOptions{Folder: "gone"}); !errors.Is(err, ErrNoFolder) {
		t.Fatalf("start: %v", err)
	}
	if len(be.removed) != 1 || len(l.List("alice")) != 0 {
		t.Errorf("removed %v, listed %v", be.removed, l.List("alice"))
	}
	be.exitCode = 0
	s, err := l.StartWith(context.Background(), alice, def, StartOptions{Folder: "here"})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Suspend(context.Background(), "alice", s.ID); err != nil {
		t.Fatal(err)
	}
	be.exitCode = ide.ExitNoFolder
	if _, err := l.Resume(context.Background(), "alice", s.ID); !errors.Is(err, ErrNoFolder) {
		t.Fatalf("resume: %v", err)
	}
	if g, _ := l.Get("alice", s.ID); g.State != StateSuspended || g.Doing != "" {
		t.Errorf("after a failed resume: %+v", g)
	}
}
