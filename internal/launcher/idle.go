package launcher

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/ide"
)

// ActivitySource says when a session last saw user activity through the proxy
// (proxy.Activity), and forgets a session once it has ended.
type ActivitySource interface {
	LastActive(id string) time.Time
	Forget(id string)
}

// The idle rule's timing (docs/design/idle.md); variables only so the live test can
// run the rule in seconds.
var (
	idleEvery = time.Minute
	// cpuWindow is what CPU use is averaged over.
	cpuWindow = 5 * time.Minute
)

const (
	// busyCores is busy, as an absolute amount (0.05 cores = 50 ms of CPU a second),
	// whatever the host or the limit.
	busyCores = 0.05
	// Reading CPU: this many containers at once, each bounded.
	cpuReaders     = 8
	cpuReadTimeout = 10 * time.Second
)

// idleState is what the idle timer knows about one running session.
type idleState struct {
	samples []cpuSample // cumulative CPU readings, oldest first
	busy    time.Time   // the last time any signal said busy
	// used is the last time a person used the session (input, or requests outside
	// the definition's Background), or it started, resumed or was kept running:
	// unlike busy, not moved by CPU or the BusyCheck. The cap counts from it.
	used time.Time
}

// programCap is how many idle timeouts a session may go unused while its BusyCheck
// says a program is still running (left open in a terminal: a REPL, an editor, a
// forgotten background job) before the idle timer suspends it anyway. Sessions busy
// on CPU never get that far, and Keep running holds it off (the user's own choice).
// The user chose 3 (2026-11-29): with the default 4 h timeout, half a day.
const programCap = 3

type cpuSample struct {
	at   time.Time
	used time.Duration
}

// RunIdle suspends idle sessions until ctx ends (docs/design/idle.md): once a minute,
// a running session of an IDE with IdleSuspend that has had no user activity and has
// used under busyCores of CPU for the whole IdleTimeout is suspended, through its save
// step, as the button would. Off when IdleTimeout is 0 or there is no ActivitySource:
// without knowing about user activity, every session is busy.
func (l *Launcher) RunIdle(ctx context.Context) {
	if l.opts.IdleTimeout <= 0 || l.opts.Activity == nil {
		return
	}
	t := time.NewTicker(idleEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.idleTick(ctx, time.Now())
		}
	}
}

// IdleAfter is how long session s may be idle before it is suspended; 0 if never
// (the timer is off, or its IDE's idle detection isn't validated).
func (l *Launcher) IdleAfter(s Session) time.Duration {
	if !s.idleSuspend || l.opts.Activity == nil {
		return 0
	}
	return l.opts.IdleTimeout
}

// IdleAt is when running session id will be suspended if it stays idle, as the timer
// sees it now; false when it doesn't know (not running, not timed, or not yet seen).
func (l *Launcher) IdleAt(id string) (time.Time, bool) {
	var keep time.Time
	l.mu.Lock()
	if s := l.sessions[id]; s != nil {
		keep = s.KeepUntil
	}
	l.mu.Unlock()
	l.idleMu.Lock()
	defer l.idleMu.Unlock()
	st := l.idleSt[id]
	if st == nil || l.opts.IdleTimeout <= 0 {
		return time.Time{}, false
	}
	busy := st.busy
	if keep.After(busy) {
		busy = keep // kept running: the clock starts when that ends
	}
	return busy.Add(l.opts.IdleTimeout), true
}

// idleTick is one round of RunIdle at now. Only RunIdle's goroutine (or a test) calls
// it; idleMu guards the state against IdleAt, never held across a suspend.
func (l *Launcher) idleTick(ctx context.Context, now time.Time) {
	if l.opts.IdleTimeout <= 0 || l.opts.Activity == nil {
		return
	}
	l.mu.Lock()
	var cands []Session
	for _, s := range l.sessions {
		if s.State == StateRunning && s.Doing == "" && s.idleSuspend {
			cands = append(cands, *s)
		}
	}
	l.mu.Unlock()
	used, ok := l.readCPU(ctx, cands)
	l.idleMu.Lock()
	if l.idleSt == nil {
		l.idleSt = map[string]*idleState{}
	}
	keep := make(map[string]bool, len(cands))
	for _, s := range cands {
		keep[s.ID] = true
	}
	for id := range l.idleSt {
		if !keep[id] {
			delete(l.idleSt, id)
		}
	}
	var due []Session
	for i, s := range cands {
		st := l.idleSt[s.ID]
		if st == nil {
			// First seen (just started, resumed or adopted): the clock starts now.
			st = &idleState{busy: now, used: now}
			l.idleSt[s.ID] = st
		}
		if s.Since.After(st.busy) {
			st.busy = s.Since
		}
		if s.Since.After(st.used) {
			st.used = s.Since
		}
		// Keep running: busy until it ends, and the idle clock starts from its end, so a
		// session is never suspended the moment the option runs out.
		if !s.KeepUntil.IsZero() {
			t := s.KeepUntil
			if t.After(now) {
				t = now
			}
			if t.After(st.busy) {
				st.busy = t
			}
			if t.After(st.used) {
				st.used = t
			}
		}
		if l.cpuBusy(st, now, used[i], ok[i]) {
			st.busy = now
		}
		// An IDE with an InputCheck: its traffic isn't the user (below instead).
		if len(s.inputCheck) == 0 {
			if t := l.opts.Activity.LastActive(s.ID); t.After(st.busy) {
				st.busy = t
			}
			if t := l.opts.Activity.LastActive(s.ID); t.After(st.used) {
				st.used = t
			}
		}
		if now.Sub(st.busy) >= l.opts.IdleTimeout {
			due = append(due, s)
		}
	}
	l.idleMu.Unlock()
	var capped []Session
	for _, s := range due {
		if len(s.inputCheck) > 0 && !l.stillIdle(ctx, s, now) {
			continue
		}
		err := l.suspend(ctx, s.Owner, s.ID, SuspendedByIdle, "")
		l.idleMu.Lock()
		switch st := l.idleSt[s.ID]; {
		case err == nil:
			delete(l.idleSt, s.ID)
		case errors.Is(err, ErrNotSaved):
			// The save step refused: R is still working. Busy, as for the button.
			st.busy = now
			l.log.Info("idle session not suspended: its save step failed", "session", s.ID, "owner", s.Owner)
			l.record(audit.SessionIdleSkipped, s.Owner, s.ID, "why", "save step failed")
		case errors.Is(err, errStillWorking):
			st.busy = now
			if now.Sub(st.used) >= programCap*l.opts.IdleTimeout {
				capped = append(capped, s)
				break
			}
			l.record(audit.SessionIdleSkipped, s.Owner, s.ID, "why", "still working")
		case errors.Is(err, errBusyUnknown):
			st.busy = now
			l.record(audit.SessionIdleSkipped, s.Owner, s.ID, "why", "busy check failed")
		default:
			st.busy = now
			l.log.Warn("idle suspend failed", "session", s.ID, "owner", s.Owner, "err", err)
		}
		l.idleMu.Unlock()
	}
	for _, s := range capped {
		l.suspendCapped(ctx, s, now)
	}
}

// suspendCapped suspends session s although its BusyCheck said a program is still
// running: nobody has used it for programCap idle timeouts. The definition's Suspend
// step still runs (RStudio's R, the R workspaces of a VS Code site image), and if it
// refuses, s keeps running, as for any idle suspend.
func (l *Launcher) suspendCapped(ctx context.Context, s Session, now time.Time) {
	l.idleMu.Lock()
	st := l.idleSt[s.ID]
	var unused time.Duration
	if st != nil {
		unused = now.Sub(st.used).Truncate(time.Minute)
	}
	l.idleMu.Unlock()
	if st == nil {
		return // gone meanwhile
	}
	l.log.Info("idle session with a program still running: suspending it anyway", "session", s.ID, "owner", s.Owner, "unused", unused)
	err := l.suspend(ctx, s.Owner, s.ID, SuspendedByIdleProgram, "", "unused", unused.String())
	l.idleMu.Lock()
	defer l.idleMu.Unlock()
	switch st := l.idleSt[s.ID]; {
	case err == nil:
		delete(l.idleSt, s.ID)
	case st == nil:
	case errors.Is(err, ErrNotSaved):
		st.busy = now
		l.log.Info("idle session not suspended: its save step failed", "session", s.ID, "owner", s.Owner)
		l.record(audit.SessionIdleSkipped, s.Owner, s.ID, "why", "save step failed")
	default:
		st.busy = now
		l.log.Warn("idle suspend failed", "session", s.ID, "owner", s.Owner, "err", err)
	}
}

// stillIdle runs session s's InputCheck, moves its idle clock to the user's last
// input, and says whether it is still idle for the whole timeout. A check that fails
// counts as busy: the clock starts again from now and the skip is recorded.
func (l *Launcher) stillIdle(ctx context.Context, s Session, now time.Time) bool {
	t, err := l.lastInput(ctx, s)
	l.idleMu.Lock()
	defer l.idleMu.Unlock()
	st := l.idleSt[s.ID]
	if st == nil {
		return false // gone meanwhile
	}
	if err != nil {
		st.busy = now
		l.log.Warn("idle session not suspended: its input check failed", "session", s.ID, "owner", s.Owner, "err", err)
		l.record(audit.SessionIdleSkipped, s.Owner, s.ID, "why", "input check failed")
		return false
	}
	if t.After(now) {
		t = now
	}
	if t.After(st.busy) {
		st.busy = t
	}
	if t.After(st.used) {
		st.used = t
	}
	return now.Sub(st.busy) >= l.opts.IdleTimeout
}

// lastInput runs session s's InputCheck: the time of the user's last input, or the
// zero time if nothing has been recorded and no browser has opened the session.
func (l *Launcher) lastInput(ctx context.Context, s Session) (time.Time, error) {
	ex, ok := l.be.(backend.OutputExecer)
	if !ok {
		return time.Time{}, errors.New("the backend can't run an input check")
	}
	cctx, cancel := context.WithTimeout(ctx, inputCheckTimeout)
	defer cancel()
	code, out, err := ex.ExecOutput(cctx, s.ContainerID, s.inputCheck)
	if err != nil {
		return time.Time{}, err
	}
	if code == ide.InputNone {
		// Nothing recorded. That means nobody opened the session only if no browser
		// has reached it either: the proxy's record is independent of whatever
		// records input in the container. If the proxy has seen the session since it
		// started or resumed, the recorder isn't working, which must never suspend
		// someone at work (atelier-1f4193e-F1). After an Atelier restart the proxy's
		// record is empty until an open tab reconnects, which it does within seconds.
		if seen := l.opts.Activity.LastActive(s.ID); !seen.IsZero() && !seen.Before(s.Since) {
			return time.Time{}, errors.New("no input recorded, though a browser has opened the session")
		}
		return time.Time{}, nil // nobody opened it: the clock stays at its own start
	}
	if code != 0 {
		return time.Time{}, fmt.Errorf("input check exited %d", code)
	}
	v := strings.TrimSpace(string(out))
	sec, err := strconv.ParseInt(v, 10, 64)
	if err != nil || sec <= 0 || len(v) > 12 {
		return time.Time{}, fmt.Errorf("input check printed %q, not a Unix time", truncate(v, 40))
	}
	return time.Unix(sec, 0), nil
}

// truncate cuts s to n bytes for a log line.
func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// cpuBusy adds a CPU reading to st and says whether the session counts as busy on CPU:
// at or above busyCores averaged over the last cpuWindow. Unknown is busy: no reading,
// fewer readings than a whole window, or a counter that went back (the container
// restarted).
func (l *Launcher) cpuBusy(st *idleState, now time.Time, used time.Duration, ok bool) bool {
	if !ok {
		st.samples = nil
		return true
	}
	if n := len(st.samples); n > 0 && used < st.samples[n-1].used {
		st.samples = nil
	}
	st.samples = append(st.samples, cpuSample{at: now, used: used})
	last := st.samples[len(st.samples)-1]
	for i := len(st.samples) - 2; i >= 0; i-- {
		span := last.at.Sub(st.samples[i].at)
		if span < cpuWindow {
			continue
		}
		st.samples = st.samples[i:] // older readings aren't needed again
		cores := (last.used - st.samples[0].used).Seconds() / span.Seconds()
		return cores >= busyCores
	}
	return true
}

// readCPU reads the cumulative CPU time of each session's container, cpuReaders at a
// time. ok[i] is false where it couldn't be read (or the backend can't read CPU).
func (l *Launcher) readCPU(ctx context.Context, cands []Session) (used []time.Duration, ok []bool) {
	used, ok = make([]time.Duration, len(cands)), make([]bool, len(cands))
	reader, can := l.be.(backend.CPUReader)
	if !can {
		return used, ok
	}
	sem := make(chan struct{}, cpuReaders)
	var wg sync.WaitGroup
	for i, s := range cands {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			cctx, cancel := context.WithTimeout(ctx, cpuReadTimeout)
			defer cancel()
			v, err := reader.CPUTime(cctx, s.ContainerID)
			if err != nil {
				l.log.Debug("read session CPU", "session", s.ID, "err", err)
				return
			}
			used[i], ok[i] = v, true
		}()
	}
	wg.Wait()
	return used, ok
}
