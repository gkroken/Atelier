package db

import (
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/launcher"
)

// The last successful pull survives later failures; a never-pulled image has no time.
func TestPullsRoundTrip(t *testing.T) {
	pool, _ := freshDB(t)
	if _, err := Migrate(ctx(t), pool); err != nil {
		t.Fatal(err)
	}
	p := NewPulls(pool)
	t1 := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	for _, r := range []launcher.PullRecord{
		{Reference: "a/r:1", State: launcher.ImagePulling, At: t1},
		{Reference: "a/r:1", State: launcher.ImageReady, Digest: "sha256:aa", At: t1},
		{Reference: "a/r:1", State: launcher.ImageFailed, Error: "manifest unknown", At: t2},
		{Reference: "b/j:2", State: launcher.ImageFailed, Error: "denied", At: t2},
	} {
		if err := p.SavePull(ctx(t), r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := p.Pulls(ctx(t))
	if err != nil || len(got) != 2 {
		t.Fatalf("Pulls = %+v, %v", got, err)
	}
	by := map[string]launcher.PullRecord{}
	for _, r := range got {
		by[r.Reference] = r
	}
	if a := by["a/r:1"]; a.State != launcher.ImageFailed || a.Error != "manifest unknown" || a.Digest != "sha256:aa" || !a.At.Equal(t1) {
		t.Errorf("a/r:1 = %+v, want failed with the last pull at %v", a, t1)
	}
	if b := by["b/j:2"]; b.State != launcher.ImageFailed || !b.At.IsZero() || b.Digest != "" {
		t.Errorf("b/j:2 = %+v, want failed, never pulled", b)
	}
	// A later success clears the error.
	if err := p.SavePull(ctx(t), launcher.PullRecord{Reference: "b/j:2", State: launcher.ImageReady, Digest: "sha256:bb", At: t2}); err != nil {
		t.Fatal(err)
	}
	got, _ = p.Pulls(ctx(t))
	for _, r := range got {
		if r.Reference == "b/j:2" && (r.State != launcher.ImageReady || r.Error != "" || !r.At.Equal(t2)) {
			t.Errorf("b/j:2 after success = %+v", r)
		}
	}
}
