package launcher

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/ide"
)

func (r *recorder) all() []audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]audit.Event(nil), r.events...)
}

// cpuBackend is fakeBackend with a CPU counter per container that the test advances.
type cpuBackend struct {
	*fakeBackend
	mu   sync.Mutex
	used map[string]time.Duration
	err  error
}

func (c *cpuBackend) CPUTime(_ context.Context, id string) (time.Duration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used[id], c.err
}

// run adds cores×d of CPU to container id.
func (c *cpuBackend) run(id string, cores float64, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.used[id] += time.Duration(cores * float64(d))
}

// activity is an ActivitySource the test sets.
type activity struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (a *activity) LastActive(id string) time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.last[id]
}
func (a *activity) Forget(id string) { a.mu.Lock(); delete(a.last, id); a.mu.Unlock() }
func (a *activity) set(id string, t time.Time) {
	a.mu.Lock()
	a.last[id] = t
	a.mu.Unlock()
}

const testIdle = 30 * time.Minute

// idleEnv is a launcher with the idle timer on (30 min) and one running session of an
// IDE with IdleSuspend, profile limit cpus, whose save step is "save".
func idleEnv(t *testing.T, cpus int) (l *Launcher, be *cpuBackend, act *activity, rec *recorder, s *Session) {
	t.Helper()
	be = &cpuBackend{fakeBackend: newFakeBackend(), used: map[string]time.Duration{}}
	act = &activity{last: map[string]time.Time{}}
	rec = &recorder{}
	l = newLauncher(be)
	l.opts.Activity, l.opts.IdleTimeout, l.opts.Audit = act, testIdle, rec
	def, _ := ideServer(t, 200)
	def.IdleSuspend, def.Suspend = true, []string{"save"}
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	var err error
	l.opts.Policy = &fakePolicy{grants: map[string]Grant{"alice": {Limited: true, Cap: 4, Profiles: []Profile{{Name: "p", CPUs: cpus, Memory: 1 << 30}}}}}
	s, err = l.StartWith(context.Background(), alice, def, StartOptions{Profile: "p"})
	if err != nil {
		t.Fatal(err)
	}
	return l, be, act, rec, s
}

// tick runs the timer every minute for d from start, with the session using cores of
// CPU throughout, and returns the time it got to.
func tick(l *Launcher, be *cpuBackend, s *Session, start time.Time, d time.Duration, cores float64) time.Time {
	now := start
	for end := start.Add(d); !now.After(end); now = now.Add(time.Minute) {
		l.idleTick(context.Background(), now)
		be.run(s.ContainerID, cores, time.Minute)
	}
	return now
}

func state(l *Launcher, id string) (string, string) {
	got, _ := l.Get("alice", id)
	return got.State, got.SuspendedBy
}

// Quiet on every signal for the whole timeout: suspended through the save step, "by
// idle", and the event says so. Not before: a new session counts as busy until a whole
// CPU window has been seen, so the earliest is the timeout plus cpuWindow.
func TestIdleSuspendsAQuietSession(t *testing.T) {
	l, be, _, rec, s := idleEnv(t, 1)
	start := time.Now().Add(time.Second)
	now := tick(l, be, s, start, testIdle+cpuWindow-2*time.Minute, 0.01)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended before the timeout: %s", st)
	}
	tick(l, be, s, now, 3*time.Minute, 0.01)
	if st, by := state(l, s.ID); st != StateSuspended || by != SuspendedByIdle {
		t.Fatalf("after the timeout: %s by %q", st, by)
	}
	if len(be.execs) == 0 || be.execs[0] != s.ContainerID+" save" {
		t.Errorf("no save step: %v", be.execs)
	}
	saw := false
	for _, e := range rec.all() {
		saw = saw || (e.Kind == audit.SessionSuspend && e.Detail["by"] == SuspendedByIdle)
	}
	if !saw {
		t.Errorf("no idle suspend event: %+v", rec.all())
	}
}

// Each busy signal keeps the session running: user activity through the proxy, or CPU
// at 0.05 cores and above. A single busy thread is busy whatever the session's limit
// (atelier-0369a0a-F1); 0.04 cores is quiet even with a 1-CPU limit.
func TestIdleBusySignals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cpus  int
		cores float64
		user  bool
		want  string
	}{
		{"quiet", 1, 0.01, false, StateSuspended},
		{"just under the CPU bar, small limit", 1, 0.04, false, StateSuspended},
		{"at the CPU bar", 1, 0.05, false, StateRunning},
		{"one busy thread under a big limit", 32, 1, false, StateRunning},
		{"user active, no CPU", 1, 0, true, StateRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, be, act, _, s := idleEnv(t, tc.cpus)
			now := time.Now().Add(time.Second)
			for end := now.Add(2 * testIdle); now.Before(end); now = now.Add(time.Minute) {
				if tc.user && now.Minute()%10 == 0 {
					act.set(s.ID, now)
				}
				l.idleTick(context.Background(), now)
				be.run(s.ContainerID, tc.cores, time.Minute)
			}
			if st, _ := state(l, s.ID); st != tc.want {
				t.Errorf("state %s, want %s", st, tc.want)
			}
		})
	}
}

// Activity restarts the clock: quiet for most of the timeout, a request, then quiet
// again for less than the timeout: still running.
func TestIdleActivityRestartsTheClock(t *testing.T) {
	l, be, act, _, s := idleEnv(t, 1)
	start := time.Now().Add(time.Second)
	now := tick(l, be, s, start, testIdle-5*time.Minute, 0)
	act.set(s.ID, now)
	now = tick(l, be, s, now, testIdle-5*time.Minute, 0)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended %v after the last activity", testIdle-5*time.Minute)
	}
	tick(l, be, s, now, 10*time.Minute, 0)
	if st, _ := state(l, s.ID); st != StateSuspended {
		t.Error("not suspended a full timeout after the last activity")
	}
}

// Whatever can't be known counts as busy: CPU that can't be read, a backend that
// can't read CPU, no activity source, the timer off; and an IDE without IdleSuspend is
// never suspended.
func TestIdleUnknownIsBusy(t *testing.T) {
	for name, setup := range map[string]func(l *Launcher, be *cpuBackend){
		"CPU read fails":      func(_ *Launcher, be *cpuBackend) { be.err = errors.New("daemon busy") },
		"backend without CPU": func(l *Launcher, be *cpuBackend) { l.be = struct{ backend.Backend }{be.fakeBackend} },
		"no activity source":  func(l *Launcher, _ *cpuBackend) { l.opts.Activity = nil },
		"timer off":           func(l *Launcher, _ *cpuBackend) { l.opts.IdleTimeout = 0 },
		"IDE not validated": func(l *Launcher, _ *cpuBackend) {
			l.mu.Lock()
			for _, s := range l.sessions {
				s.idleSuspend = false
			}
			l.mu.Unlock()
		},
	} {
		t.Run(name, func(t *testing.T) {
			l, be, _, _, s := idleEnv(t, 1)
			setup(l, be)
			tick(l, be, s, time.Now().Add(time.Second), 2*testIdle, 0)
			if st, _ := state(l, s.ID); st != StateRunning {
				t.Errorf("suspended: %s", st)
			}
		})
	}
}

// A save step that fails at the timeout (R still working) leaves the session running,
// records why, and restarts the clock: no second try for another full timeout.
func TestIdleSaveStepFailureKeepsItRunning(t *testing.T) {
	l, be, _, rec, s := idleEnv(t, 1)
	be.execCode = 1
	now := tick(l, be, s, time.Now().Add(time.Second), testIdle+cpuWindow+time.Minute, 0)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended although the save failed: %s", st)
	}
	skipped := 0
	for _, e := range rec.all() {
		if e.Kind == audit.SessionIdleSkipped && e.Session == s.ID && e.Detail["why"] == "save step failed" {
			skipped++
		}
	}
	tries := len(be.execs)
	tick(l, be, s, now, testIdle-5*time.Minute, 0)
	if skipped != 1 || len(be.execs) != tries {
		t.Errorf("skipped events %d (want 1); save tries before %d, after %d (want no new try)", skipped, tries, len(be.execs))
	}
}

// A BusyCheck runs before an idle suspend only: while it fails, the session stays
// running (one skipped event, the clock reset); once it passes, the idle suspend goes
// ahead. The Suspend button never runs it.
func TestIdleBusyCheck(t *testing.T) {
	l, be, _, rec, s := idleEnv(t, 1)
	def, _ := l.lookup("")
	def.Suspend, def.BusyCheck = nil, []string{"busy?"}
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	be.execCode = 1
	now := tick(l, be, s, time.Now().Add(time.Second), testIdle+cpuWindow+time.Minute, 0)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended although the IDE is still working: %s", st)
	}
	skipped := 0
	for _, e := range rec.all() {
		if e.Kind == audit.SessionIdleSkipped && e.Session == s.ID && e.Detail["why"] == "still working" {
			skipped++
		}
	}
	if skipped != 1 || len(be.execs) != 1 || be.execs[0] != s.ContainerID+" busy?" {
		t.Fatalf("skipped %d (want 1); execs %q (want one busy check)", skipped, be.execs)
	}
	be.execCode = 0
	tick(l, be, s, now, testIdle+time.Minute, 0)
	if st, by := state(l, s.ID); st != StateSuspended || by != SuspendedByIdle {
		t.Fatalf("after the work ended: %s by %q", st, by)
	}

	// A check that can't run or times out (Exec returns 0 with an error then) is busy
	// too: never read as "not working" (atelier-f32d6c7-F1).
	l3, be3, _, rec3, s3 := idleEnv(t, 1)
	l3.lookup = func(string) (ide.Definition, error) { return def, nil }
	be3.execCode, be3.execErr = 0, context.DeadlineExceeded
	tick(l3, be3, s3, time.Now().Add(time.Second), testIdle+cpuWindow+time.Minute, 0)
	if st, _ := state(l3, s3.ID); st != StateRunning {
		t.Fatalf("a busy check that errored let the idle suspend through: %s", st)
	}
	for _, c := range be3.lifecycle {
		if strings.HasPrefix(c, "stop ") {
			t.Fatalf("a busy check that errored still stopped the container: %q", be3.lifecycle)
		}
	}
	n := 0
	for _, e := range rec3.all() {
		if e.Kind == audit.SessionIdleSkipped && e.Session == s3.ID && e.Detail["why"] == "busy check failed" {
			n++
		}
	}
	if n != 1 || len(be3.execs) != 1 {
		t.Errorf("%d busy-check-failed skips (want 1); execs %q (want one busy check)", n, be3.execs)
	}

	// The button: no busy check, even when it would fail.
	l2, be2, _, _, s2 := idleEnv(t, 1)
	l2.lookup = func(string) (ide.Definition, error) { return def, nil }
	be2.execCode = 1
	if err := l2.Suspend(context.Background(), "alice", s2.ID); err != nil {
		t.Fatalf("Suspend button: %v", err)
	}
	if len(be2.execs) != 0 {
		t.Errorf("the Suspend button ran %q", be2.execs)
	}
}

// A CPU counter that goes back (the container restarted) or a session resumed since
// the last tick starts the window again: busy until a whole new window is seen.
func TestIdleCPUWindow(t *testing.T) {
	l := newLauncher(newFakeBackend())
	st := &idleState{}
	t0 := time.Now()
	for i := 0; i < 5; i++ {
		if !l.cpuBusy(st, t0.Add(time.Duration(i)*time.Minute), 0, true) {
			t.Fatalf("minute %d: quiet before a whole window", i)
		}
	}
	if l.cpuBusy(st, t0.Add(5*time.Minute), 0, true) {
		t.Fatal("a whole quiet window read as busy")
	}
	if !l.cpuBusy(st, t0.Add(6*time.Minute), 0, false) || st.samples != nil {
		t.Fatal("an unreadable minute isn't busy, or kept old readings")
	}
	st = &idleState{samples: []cpuSample{{t0, time.Hour}}}
	if !l.cpuBusy(st, t0.Add(10*time.Minute), time.Second, true) || len(st.samples) != 1 {
		t.Errorf("a counter that went back: %+v", st.samples)
	}
	// Readings older than the window are dropped once a whole window exists.
	st = &idleState{}
	for i := 0; i <= 20; i++ {
		l.cpuBusy(st, t0.Add(time.Duration(i)*time.Minute), 0, true)
	}
	if len(st.samples) > 6 {
		t.Errorf("kept %d readings", len(st.samples))
	}
}

// The pages' view of the timer: IdleAfter is the timeout for a timed IDE, else 0;
// IdleAt is the last busy moment plus the timeout, and moves with activity.
func TestIdleAtAndAfter(t *testing.T) {
	l, be, act, _, s := idleEnv(t, 1)
	if got := l.IdleAfter(*s); got != testIdle {
		t.Errorf("IdleAfter = %v", got)
	}
	if _, ok := l.IdleAt(s.ID); ok {
		t.Error("IdleAt known before the timer saw the session")
	}
	start := time.Now().Add(time.Second)
	now := tick(l, be, s, start, 10*time.Minute, 0)
	at, ok := l.IdleAt(s.ID)
	// Busy until a whole CPU window has been seen: the last busy tick is at start+cpuWindow-1min.
	if want := start.Add(cpuWindow - time.Minute + testIdle); !ok || !at.Equal(want) {
		t.Errorf("IdleAt = %v %v, want %v", at, ok, want)
	}
	act.set(s.ID, now)
	l.idleTick(context.Background(), now)
	if at, _ := l.IdleAt(s.ID); !at.Equal(now.Add(testIdle)) {
		t.Errorf("after activity IdleAt = %v, want %v", at, now.Add(testIdle))
	}
	l.mu.Lock()
	for _, x := range l.sessions {
		x.idleSuspend = false
	}
	l.mu.Unlock()
	got, _ := l.Get("alice", s.ID)
	if l.IdleAfter(got) != 0 {
		t.Error("IdleAfter for an IDE without idle detection")
	}
}

// The cap: a session whose BusyCheck keeps saying a program is running, but that
// nobody uses, is suspended anyway once it has gone unused for programCap idle
// timeouts, by SuspendedByIdleProgram, recording how long. Use (requests outside
// Background) starts the count again. A save step that refuses still keeps it running.
func TestIdleProgramCap(t *testing.T) {
	def, _ := ideServer(t, 200)
	def.IdleSuspend, def.Suspend, def.BusyCheck = true, nil, []string{"busy?"}
	setup := func() (*Launcher, *cpuBackend, *activity, *recorder, *Session) {
		l, be, act, rec, s := idleEnv(t, 1)
		l.lookup = func(string) (ide.Definition, error) { return def, nil }
		be.execCode = 1 // a program left running, always
		return l, be, act, rec, s
	}
	l, be, _, rec, s := setup()
	start := time.Now().Add(time.Second)
	now := tick(l, be, s, start, programCap*testIdle-2*time.Minute, 0)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended %v unused, before the cap: %s", now.Sub(start), st)
	}
	tick(l, be, s, now, testIdle+cpuWindow+time.Minute, 0)
	if st, by := state(l, s.ID); st != StateSuspended || by != SuspendedByIdleProgram {
		t.Fatalf("past the cap: %s by %q", st, by)
	}
	var unused string
	for _, e := range rec.all() {
		if e.Kind == audit.SessionSuspend && e.Session == s.ID {
			if e.Detail["by"] != SuspendedByIdleProgram {
				t.Errorf("suspend recorded by %q", e.Detail["by"])
			}
			unused = e.Detail["unused"]
		}
	}
	if d, err := time.ParseDuration(unused); err != nil || d < programCap*testIdle {
		t.Errorf("recorded unused %q, want at least %v", unused, programCap*testIdle)
	}

	// Someone uses it two timeouts in: the count starts again from then.
	l, be, act, _, s := setup()
	now = tick(l, be, s, start, 2*testIdle, 0)
	act.set(s.ID, now)
	now = tick(l, be, s, now.Add(time.Minute), 2*testIdle, 0)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended by the cap %v after it was used: %s", 2*testIdle, st)
	}
	tick(l, be, s, now, testIdle+cpuWindow+time.Minute, 0)
	if st, by := state(l, s.ID); st != StateSuspended || by != SuspendedByIdleProgram {
		t.Fatalf("a cap after the use: %s by %q", st, by)
	}

	// A save step that refuses (R busy): still running, the skip recorded.
	def.Suspend = []string{"save"}
	l, be, _, rec, s = setup()
	tick(l, be, s, start, programCap*testIdle+testIdle+cpuWindow, 0)
	if st, _ := state(l, s.ID); st != StateRunning {
		t.Fatalf("suspended although its save step refused: %s", st)
	}
	saveSkips := 0
	for _, e := range rec.all() {
		if e.Kind == audit.SessionIdleSkipped && e.Detail["why"] == "save step failed" {
			saveSkips++
		}
	}
	if saveSkips == 0 {
		t.Error("no skip recorded for the refused save step")
	}
}

// The cap's other two sources of use (atelier-39dfeab-N1): a code-server session whose
// InputCheck shows input now and then is never capped, though its BusyCheck always
// says a program is running; and the count starts from the end of Keep running.
func TestIdleProgramCapUse(t *testing.T) {
	def, _ := ideServer(t, 200)
	def.IdleSuspend, def.Suspend, def.BusyCheck = true, nil, []string{"busy?"}

	l, be, act, _, s := inputEnv(t)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	be.execCode = 1 // a REPL left open in a terminal
	start := time.Now().Add(time.Second)
	now := start
	// Typing in the editor every 1.5 timeouts, for 6: the session comes due between
	// (the BusyCheck runs and says "still working"), but the cap never does.
	every := testIdle * 3 / 2
	for i := 0; i < 4; i++ {
		be.set(func(b *inputBackend) { b.last = now })
		now = inputTick(l, be, act, s, now, every, false)
	}
	if be.calls == 0 {
		t.Fatal("the session never came due: the test checks nothing")
	}
	if st, by := state(l, s.ID); st != StateRunning {
		t.Fatalf("capped %v in, though the user typed every %v: %s by %q", now.Sub(start), every, st, by)
	}

	l2, be2, _, _, s2 := idleEnv(t, 1)
	l2.lookup = func(string) (ide.Definition, error) { return def, nil }
	be2.execCode = 1
	keep := start.Add(4 * testIdle)
	l2.mu.Lock()
	l2.sessions[s2.ID].KeepUntil = keep
	l2.mu.Unlock()
	now = tick(l2, be2, s2, start, 4*testIdle, 0)
	now = tick(l2, be2, s2, now, programCap*testIdle-2*time.Minute-now.Sub(keep), 0)
	if st, by := state(l2, s2.ID); st != StateRunning {
		t.Fatalf("capped %v after Keep running ended, before %d timeouts: %s by %q", now.Sub(keep), programCap, st, by)
	}
	tick(l2, be2, s2, now, testIdle+cpuWindow, 0)
	if st, by := state(l2, s2.ID); st != StateSuspended || by != SuspendedByIdleProgram {
		t.Fatalf("%d timeouts after Keep running ended: %s by %q", programCap, st, by)
	}
}
