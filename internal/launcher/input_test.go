package launcher

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/ide"
)

// inputBackend is cpuBackend with an InputCheck answer: the last input time it prints
// (or out verbatim, a failing exit code, or an error).
type inputBackend struct {
	*cpuBackend
	mu    sync.Mutex
	last  time.Time
	out   string
	code  int
	err   error
	calls int
}

func (b *inputBackend) ExecOutput(_ context.Context, _ string, cmd []string) (int, []byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	if b.err != nil {
		return 0, nil, b.err
	}
	if b.out != "" {
		return b.code, []byte(b.out), nil
	}
	return b.code, []byte(strconv.FormatInt(b.last.Unix(), 10) + "\n"), nil
}

func (b *inputBackend) set(f func(*inputBackend)) { b.mu.Lock(); f(b); b.mu.Unlock() }

// inputEnv is idleEnv with the session's IDE using an InputCheck.
func inputEnv(t *testing.T) (*Launcher, *inputBackend, *activity, *recorder, *Session) {
	l, be, act, rec, s := idleEnv(t, 1)
	ib := &inputBackend{cpuBackend: be}
	l.be = ib
	l.mu.Lock()
	l.sessions[s.ID].inputCheck = []string{"input-check"}
	l.mu.Unlock()
	return l, ib, act, rec, s
}

// inputTick is tick, with proxy activity on every minute (code-server's own traffic,
// which must not count) and, if typing, an input every minute too.
func inputTick(l *Launcher, be *inputBackend, act *activity, s *Session, start time.Time, d time.Duration, typing bool) time.Time {
	now := start
	for end := start.Add(d); !now.After(end); now = now.Add(time.Minute) {
		act.set(s.ID, now)
		if typing {
			be.set(func(b *inputBackend) { b.last = now })
		}
		l.idleTick(context.Background(), now)
		be.run(s.ContainerID, 0, time.Minute)
	}
	return now
}

// Traffic alone doesn't keep it running; input does, and the session is suspended a
// whole timeout after the last input. The check runs only once the session is due.
func TestInputCheckDecidesIdle(t *testing.T) {
	l, be, act, rec, s := inputEnv(t)
	start := time.Now().Add(time.Second)
	be.set(func(b *inputBackend) { b.last = start })
	now := inputTick(l, be, act, s, start, testIdle+cpuWindow-2*time.Minute, false)
	if be.calls != 0 {
		t.Errorf("the input check ran %d times before the session was due", be.calls)
	}
	// Typing for an hour, with traffic throughout: running.
	now = inputTick(l, be, act, s, now, time.Hour, true)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended while the user typed: %s", st)
	}
	if at, ok := l.IdleAt(s.ID); !ok || at.Before(now.Add(testIdle-2*time.Minute)) {
		t.Errorf("IdleAt %v, want about a timeout after the last input (%v)", at, now)
	}
	// Stops typing; the tab's traffic goes on. Not suspended within the timeout…
	lastInput := now.Add(-time.Minute)
	now = inputTick(l, be, act, s, now, testIdle-3*time.Minute, false)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended %v after the last input, before the timeout", now.Sub(lastInput))
	}
	// …then suspended, by idle, although the traffic never stopped.
	inputTick(l, be, act, s, now, 3*time.Minute, false)
	if st, by := state(l, s.ID); st != StateSuspended || by != SuspendedByIdle {
		t.Fatalf("a timeout after the last input: %s by %q", st, by)
	}
	var skips int
	for _, e := range rec.all() {
		if e.Kind == audit.SessionIdleSkipped {
			skips++
		}
	}
	if skips != 0 {
		t.Errorf("%d idle skips recorded for a working check", skips)
	}
}

// A check that fails, exits non-zero, or prints something else never suspends: the
// skip is recorded and the clock starts again, so it isn't run every minute either.
func TestInputCheckFailureKeepsRunning(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(*inputBackend)
	}{
		{"error", func(b *inputBackend) { b.err = errors.New("docker gone") }},
		{"exit 1", func(b *inputBackend) { b.out, b.code = "1795946499\n", 1 }},
		{"no file", func(b *inputBackend) { b.out, b.code = " ", 0 }},
		{"garbage", func(b *inputBackend) { b.out = "yesterday" }},
		{"zero", func(b *inputBackend) { b.out = "0" }},
		{"huge", func(b *inputBackend) { b.out = fmt.Sprint(int64(1) << 62) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, be, act, rec, s := inputEnv(t)
			be.set(c.f)
			start := time.Now().Add(time.Second)
			inputTick(l, be, act, s, start, testIdle+cpuWindow+testIdle/2, false)
			if st, _ := state(l, s.ID); st != StateRunning {
				t.Fatalf("suspended with a failed check: %s", st)
			}
			if be.calls != 1 {
				t.Errorf("the check ran %d times in half a timeout after failing, want 1", be.calls)
			}
			var why string
			for _, e := range rec.all() {
				if e.Kind == audit.SessionIdleSkipped && e.Session == s.ID {
					why = e.Detail["why"]
				}
			}
			if why != "input check failed" {
				t.Errorf("skip recorded as %q", why)
			}
		})
	}
}

// A backend that can't run a check is the same as a failed check.
func TestInputCheckWithoutOutputExec(t *testing.T) {
	l, be, act, _, s := idleEnv(t, 1)
	l.mu.Lock()
	l.sessions[s.ID].inputCheck = []string{"input-check"}
	l.mu.Unlock()
	start := time.Now().Add(time.Second)
	now := start
	for end := start.Add(testIdle + cpuWindow + time.Minute); !now.After(end); now = now.Add(time.Minute) {
		act.set(s.ID, time.Time{})
		l.idleTick(context.Background(), now)
		be.run(s.ContainerID, 0, time.Minute)
	}
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended without a way to check input: %s", st)
	}
}

// A session nobody opened (InputNone, and no traffic since it started) is suspended
// by idle once due, and no skip is recorded; until then it runs.
func TestInputCheckNoInputYet(t *testing.T) {
	l, be, act, rec, s := inputEnv(t)
	be.set(func(b *inputBackend) { b.out, b.code = "", ide.InputNone })
	start := time.Now().Add(time.Second)
	tick := func(from time.Time, d time.Duration) time.Time {
		now := from
		for end := from.Add(d); !now.After(end); now = now.Add(time.Minute) {
			act.set(s.ID, time.Time{})
			l.idleTick(context.Background(), now)
			be.run(s.ContainerID, 0, time.Minute)
		}
		return now
	}
	now := tick(start, testIdle-2*time.Minute)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended before a timeout: %s", st)
	}
	tick(now, cpuWindow+3*time.Minute)
	if st, by := state(l, s.ID); st != StateSuspended || by != SuspendedByIdle {
		t.Fatalf("an unopened session after a timeout: %s by %q", st, by)
	}
	for _, e := range rec.all() {
		if e.Kind == audit.SessionIdleSkipped {
			t.Errorf("idle skip recorded for no input yet: %v", e.Detail)
		}
	}
}

// InputNone from a session the proxy has seen traffic for means the input recorder
// isn't working (atelier-1f4193e-F1): never suspended, and the skip is recorded.
func TestInputCheckNoInputButOpened(t *testing.T) {
	l, be, act, rec, s := inputEnv(t)
	be.set(func(b *inputBackend) { b.out, b.code = "", ide.InputNone })
	start := time.Now().Add(time.Second)
	inputTick(l, be, act, s, start, 2*testIdle+cpuWindow, false)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended with traffic but nothing recorded: %s", st)
	}
	var why string
	for _, e := range rec.all() {
		if e.Kind == audit.SessionIdleSkipped {
			why = e.Detail["why"]
		}
	}
	if why != "input check failed" {
		t.Errorf("skip recorded as %q", why)
	}
}

// Traffic from before the session last started or resumed doesn't count as opening
// it: InputNone then means nobody opened it since, and it suspends once due.
func TestInputCheckNoInputSinceResume(t *testing.T) {
	l, be, act, _, s := inputEnv(t)
	be.set(func(b *inputBackend) { b.out, b.code = "", ide.InputNone })
	l.mu.Lock()
	since := l.sessions[s.ID].Since
	l.mu.Unlock()
	if since.IsZero() {
		t.Fatal("the test session has no Since")
	}
	before := since.Add(-time.Hour)
	now := time.Now().Add(time.Second)
	for end := now.Add(testIdle + cpuWindow + 3*time.Minute); !now.After(end); now = now.Add(time.Minute) {
		act.set(s.ID, before)
		l.idleTick(context.Background(), now)
		be.run(s.ContainerID, 0, time.Minute)
	}
	if st, by := state(l, s.ID); st != StateSuspended || by != SuspendedByIdle {
		t.Fatalf("traffic only before it started: %s by %q", st, by)
	}
}
