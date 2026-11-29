package launcher

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/proxy"
)

// Suspending stops a session's container and keeps it (ADR-0010): its memory is
// freed, its files stay, and Resume starts it again, at about the cost of a start.
const (
	suspendHookTimeout = 60 * time.Second // the definition's Suspend (RStudio saving R)
	busyCheckTimeout   = 20 * time.Second // the definition's BusyCheck, before idle only
	inputCheckTimeout  = 10 * time.Second // the definition's InputCheck, before idle only
	stopTimeout        = 30 * time.Second // then SIGTERM, then SIGKILL
)

// ErrBusy: a suspend, resume or quit of that session is already under way.
var ErrBusy = errors.New("session busy: try again in a moment")

// ErrNotSaved: the IDE's save step failed, so the session was left running rather
// than stopped with its unsaved state lost.
// errStillWorking: the definition's BusyCheck said the IDE is still working, so an idle
// suspend was not done.
var errStillWorking = errors.New("the IDE is still working")

// errBusyUnknown: the BusyCheck could not run or timed out, so whether the IDE is
// working is unknown, which counts as working.
var errBusyUnknown = errors.New("busy check failed")

var ErrNotSaved = errors.New("the IDE could not save its state, so the session was left running; save your work and try again")

// claim marks user's session id as doing one operation, if it is in state want. A
// resume must also fit under cap (0: none), checked under the same lock as the claim.
func (l *Launcher) claim(user, id, want, doing string, cap int) (*Session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.sessions[id]
	if !ok || s.Owner != user {
		return nil, ErrNotFound
	}
	if s.Doing != "" {
		return nil, ErrBusy
	}
	if s.State != want {
		return nil, fmt.Errorf("session %s is %s, not %s", id, s.State, want)
	}
	if doing == DoingResume && cap > 0 && l.activeLocked(user) >= cap {
		return nil, AtCapError{cap}
	}
	s.Doing = doing
	return s, nil
}

// release ends the operation claim began, leaving the session in state.
func (l *Launcher) release(s *Session, state string) {
	l.mu.Lock()
	if s.State != state {
		s.Since = time.Now()
	}
	s.State, s.Doing = state, ""
	if state != StateSuspended {
		s.SuspendedBy = ""
	}
	l.mu.Unlock()
}

// Suspend runs the definition's Suspend step, stops the container and records the
// session as suspended. Only its owner may (admins and the idle timer come later).
// Once begun it finishes on its own time, like a quit. If the save step fails
// (ErrNotSaved) or the container can't be stopped, the session stays running: a
// suspend the user asked for never throws away what is in memory
// (atelier-0740cf8-N1).
func (l *Launcher) Suspend(ctx context.Context, user, id string) error {
	return l.suspend(ctx, user, id, SuspendedByUser, "")
}

// suspend is Suspend of user's session, recording why (SuspendedBy*), for an admin's,
// who (actor), and kv in the audit record. The idle timer calls it too: with
// SuspendedByIdle the definition's BusyCheck runs first; SuspendedByIdleProgram is
// the cap, past it.
func (l *Launcher) suspend(ctx context.Context, user, id, by, actor string, kv ...string) error {
	s, err := l.claim(user, id, StateRunning, DoingSuspend, 0)
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	def, derr := l.lookup(s.IDE)
	if derr == nil && by == SuspendedByIdle && len(def.BusyCheck) > 0 {
		hctx, cancel := context.WithTimeout(ctx, busyCheckTimeout)
		code, err := l.be.Exec(hctx, s.ContainerID, def.BusyCheck)
		cancel()
		if err != nil || code != 0 {
			l.release(s, StateRunning)
			if err != nil { // couldn't run, or timed out: unknown, so busy
				l.log.Warn("busy check failed; left running", "session", id, "err", err)
				return fmt.Errorf("suspend session %s: %w: %v", id, errBusyUnknown, err)
			}
			// The exit code tells "working" from a check that can't run in this image
			// (127: a command it needs, curl or pgrep, is missing).
			l.log.Info("busy check: still working; left running", "session", id, "exit", code)
			return fmt.Errorf("suspend session %s: %w", id, errStillWorking)
		}
	}
	if derr == nil && len(def.Suspend) > 0 {
		hctx, cancel := context.WithTimeout(ctx, suspendHookTimeout)
		code, err := l.be.Exec(hctx, s.ContainerID, def.Suspend)
		cancel()
		if err != nil || code != 0 {
			l.log.Warn("session suspend step failed; left running", "session", id, "exit", code, "err", err)
			l.release(s, StateRunning)
			return fmt.Errorf("suspend session %s: %w", id, ErrNotSaved)
		}
	}
	sctx, cancel := context.WithTimeout(ctx, stopTimeout+10*time.Second)
	err = l.be.Stop(sctx, s.ContainerID, stopTimeout)
	cancel()
	if err != nil {
		l.release(s, StateRunning)
		return fmt.Errorf("suspend session %s: %w", id, err)
	}
	// Not fatal: if unrecorded, Resumed accepts the running row, and the next start
	// finds it running with the container stopped and lists it suspended (Reconcile).
	l.storeOp(ctx, "record suspend", id, func(c context.Context) error { return l.store.Suspended(c, id, by) })
	l.mu.Lock()
	s.SuspendedBy = by
	l.mu.Unlock()
	l.release(s, StateSuspended)
	l.log.Info("session suspended", "session", id, "owner", user, "by", by, "actor", actor)
	l.recordAs(audit.SessionSuspend, user, actor, id, append([]string{"by", by}, kv...)...)
	return nil
}

// Resume starts a suspended session's container again and waits for its IDE, as a
// start does. On failure the container is stopped again and the session stays
// suspended, its files untouched.
func (l *Launcher) Resume(ctx context.Context, user, id string) (*Session, error) {
	// A resume counts against the cap like a start (D2). The profile isn't checked
	// again: a session may resume with a profile its owner has since lost (D8).
	g, err := l.Grant(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("resume session %s: %w", id, err)
	}
	s, err := l.claim(user, id, StateSuspended, DoingResume, g.Cap)
	if err != nil {
		return nil, err
	}
	def, err := l.lookup(s.IDE)
	if err != nil {
		l.release(s, StateSuspended)
		return nil, fmt.Errorf("resume session %s: %w", id, err)
	}
	fail := func(err error) (*Session, error) {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout+10*time.Second)
		defer cancel()
		if serr := l.be.Stop(sctx, s.ContainerID, stopTimeout); serr != nil {
			l.log.Warn("stop session after failed resume", "session", id, "err", serr)
		}
		l.release(s, StateSuspended)
		return nil, fmt.Errorf("resume session %s: %w", id, err)
	}
	if err := l.be.Start(ctx, s.ContainerID); err != nil {
		return fail(err)
	}
	// Routed as started (the port and prefix handling it was created with); the
	// address can change across a stop.
	strip := s.Route.StripPrefix
	def.Port, def.StripPrefix = s.port, strip
	target, err := l.waitHealthy(ctx, s.ContainerID, def, proxy.Prefix+id)
	if err != nil {
		return fail(err)
	}
	sctx, cancel := context.WithTimeout(ctx, storeTimeout)
	err = l.store.Resumed(sctx, id)
	cancel()
	if err != nil {
		return fail(fmt.Errorf("record it: %w", err))
	}
	l.mu.Lock()
	s.Route = proxy.Route{Target: target, StripPrefix: strip}
	s.State, s.Doing, s.Since, s.SuspendedBy = StateRunning, "", time.Now(), ""
	out := *s
	l.mu.Unlock()
	l.log.Info("session resumed", "session", id, "owner", user)
	l.record(audit.SessionResume, user, id)
	return &out, nil
}
