package launcher

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
)

// Keep running: only the owner sets it, only where idle suspension applies; while on,
// a quiet session isn't suspended, and once it ends the idle clock starts from then.
func TestKeepRunning(t *testing.T) {
	l, be, _, rec, s := idleEnv(t, 1)
	l.opts.KeepRunningMax = 2 * time.Hour
	ctx := context.Background()
	if _, err := l.SetKeepRunning(ctx, "bob", s.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob set alice's Keep running: %v", err)
	}
	until, err := l.SetKeepRunning(ctx, "alice", s.ID, true)
	if err != nil || time.Until(until) < 2*time.Hour-time.Minute || time.Until(until) > 2*time.Hour {
		t.Fatalf("on: %v %v", until, err)
	}
	if got, _ := l.Get("alice", s.ID); !got.KeepUntil.Equal(until) {
		t.Errorf("session keeps %v, want %v", got.KeepUntil, until)
	}
	if at, ok := l.IdleAt(s.ID); ok && at.Before(until.Add(testIdle)) {
		t.Errorf("IdleAt %v, before Keep running ends + the timeout", at)
	}
	var saw bool
	for _, e := range rec.all() {
		saw = saw || (e.Kind == audit.SessionKeepRunning && e.Session == s.ID && e.Detail["until"] == until.UTC().Format(time.RFC3339))
	}
	if !saw {
		t.Error("no session_keep_running event")
	}
	// Quiet past the timeout while kept: still running.
	start := time.Now().Add(time.Second)
	now := tick(l, be, s, start, testIdle+cpuWindow+10*time.Minute, 0)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended while kept running: %s", st)
	}
	// It ends (moved into the past here): suspended a whole timeout after its end.
	l.mu.Lock()
	l.sessions[s.ID].KeepUntil = now
	l.mu.Unlock()
	tick(l, be, s, now, testIdle-2*time.Minute, 0)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended right after Keep running ended: %s", st)
	}
	tick(l, be, s, now.Add(testIdle-time.Minute), 3*time.Minute, 0)
	if st, by := state(l, s.ID); st != StateSuspended || by != SuspendedByIdle {
		t.Fatalf("a timeout after Keep running ended: %s by %q", st, by)
	}
}

// Not offered: the option off in atelier.yaml, or an IDE the idle timer never
// suspends. Turning it off always works.
func TestKeepRunningNotOffered(t *testing.T) {
	l, _, _, _, s := idleEnv(t, 1)
	ctx := context.Background()
	if _, err := l.SetKeepRunning(ctx, "alice", s.ID, true); !errors.Is(err, ErrKeepNotOffered) {
		t.Errorf("with keepRunningMax never: %v", err)
	}
	l.opts.KeepRunningMax = time.Hour
	l.mu.Lock()
	l.sessions[s.ID].idleSuspend = false
	l.mu.Unlock()
	if _, err := l.SetKeepRunning(ctx, "alice", s.ID, true); !errors.Is(err, ErrKeepNotOffered) {
		t.Errorf("for an IDE without idle suspension: %v", err)
	}
	if until, err := l.SetKeepRunning(ctx, "alice", s.ID, false); err != nil || !until.IsZero() {
		t.Errorf("off: %v %v", until, err)
	}
}
