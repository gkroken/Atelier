package launcher

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gkroken/Atelier/internal/ide"
)

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "   ": "", "  Thesis  ": "Thesis", "Øl & brød — 2026": "Øl & brød — 2026",
		strings.Repeat("é", MaxNameLen): strings.Repeat("é", MaxNameLen),
	} {
		if got, err := CleanName(in); err != nil || got != want {
			t.Errorf("CleanName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		strings.Repeat("x", MaxNameLen+1), "two\nlines", "tab\there", "bidi‮evil", "zero​width", "bad\xffutf8",
	} {
		if _, err := CleanName(in); !errors.Is(err, ErrName) {
			t.Errorf("CleanName(%q) accepted", in)
		}
	}
}

// A name given at start is kept on the session and the row; Rename changes both; only
// the owner may rename; a bad name is refused before anything starts.
func TestSessionNames(t *testing.T) {
	be, store := newFakeBackend(), NewMemStore()
	l := newLauncherWith(be, store)
	def, _ := ideServer(t, 200)
	ctx := context.Background()
	s, err := l.StartWith(ctx, alice, def, StartOptions{Name: " Thesis "})
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Thesis" || store.recs[s.ID].Name != "Thesis" {
		t.Errorf("start: session %q, row %q", s.Name, store.recs[s.ID].Name)
	}
	if err := l.Rename(ctx, "bob", s.ID, "mine now"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob renamed alice's session: %v", err)
	}
	if err := l.Rename(ctx, "alice", s.ID, "two\nlines"); !errors.Is(err, ErrName) {
		t.Errorf("bad rename: %v", err)
	}
	if err := l.Rename(ctx, "alice", s.ID, "Chapter 4"); err != nil {
		t.Fatal(err)
	}
	if g, _ := l.Get("alice", s.ID); g.Name != "Chapter 4" || store.recs[s.ID].Name != "Chapter 4" {
		t.Errorf("rename: session %q, row %q", g.Name, store.recs[s.ID].Name)
	}
	created := len(be.specs)
	if _, err := l.StartWith(ctx, alice, def, StartOptions{Name: strings.Repeat("x", 81)}); !errors.Is(err, ErrName) {
		t.Errorf("long name: %v", err)
	}
	if len(be.specs) != created {
		t.Error("a container was created for a refused name")
	}
}

// Suspend records "user"; resume clears it, in the session and the row.
func TestSuspendedBy(t *testing.T) {
	store := NewMemStore()
	l := newLauncherWith(newFakeBackend(), store)
	def, _ := ideServer(t, 200)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	ctx := context.Background()
	s, err := l.Start(ctx, alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Suspend(ctx, "alice", s.ID); err != nil {
		t.Fatal(err)
	}
	if g, _ := l.Get("alice", s.ID); g.SuspendedBy != SuspendedByUser || store.recs[s.ID].SuspendedBy != SuspendedByUser {
		t.Errorf("suspended: session %q, row %q", g.SuspendedBy, store.recs[s.ID].SuspendedBy)
	}
	if _, err := l.Resume(ctx, "alice", s.ID); err != nil {
		t.Fatal(err)
	}
	if g, _ := l.Get("alice", s.ID); g.SuspendedBy != "" || store.recs[s.ID].SuspendedBy != "" {
		t.Errorf("resumed: session %q, row %q", g.SuspendedBy, store.recs[s.ID].SuspendedBy)
	}
}
