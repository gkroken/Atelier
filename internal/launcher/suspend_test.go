package launcher

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/ide"
)

func resolves(l *Launcher, user, id string) bool {
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Test-User", user)
	_, err := l.Resolve(req, id)
	return err == nil
}

// Suspend runs the definition's save step, stops the container (kept), and the
// session is listed as suspended but not routed; Resume starts it, waits for the
// IDE, and routes it again. Both are recorded and audited.
func TestSuspendAndResume(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, srv := ideServer(t, 200)
	def.Suspend = []string{"save", "it"}
	l := newLauncherWith(be, st)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	rec := &recorder{}
	l.opts.Audit = rec
	s, err := l.Start(context.Background(), alice, def)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Suspend(context.Background(), "alice", s.ID); err != nil {
		t.Fatal(err)
	}
	if strings.Join(be.execs, "|") != s.ContainerID+" save it" || strings.Join(be.lifecycle, "|") != "start "+s.ContainerID+"|stop "+s.ContainerID {
		t.Errorf("execs %v, lifecycle %v: want the save step, then a stop", be.execs, be.lifecycle)
	}
	if got := l.List("alice"); len(got) != 1 || got[0].State != StateSuspended {
		t.Errorf("listed %+v", got)
	}
	if resolves(l, "alice", s.ID) {
		t.Error("a suspended session is routed")
	}
	if r, _ := liveRecord(t, st, s.ID); r.State != StateSuspended || be.wasRemoved(s.ContainerID) {
		t.Errorf("row %s, container removed %v", r.State, be.wasRemoved(s.ContainerID))
	}

	got, err := l.Resume(context.Background(), "alice", s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateRunning || got.Route.Target.String() != srv.URL || !resolves(l, "alice", s.ID) {
		t.Errorf("after resume: %+v, routed %v", got, resolves(l, "alice", s.ID))
	}
	if r, _ := liveRecord(t, st, s.ID); r.State != StateRunning {
		t.Errorf("row %s after resume", r.State)
	}
	if k := rec.kinds(s.ID); strings.Join(k, ",") != "session_start:alice:,session_suspend:alice:,session_resume:alice:" {
		t.Errorf("audit %v", k)
	}
}

// Only the owner, and only from the right state.
func TestSuspendResumeRefusals(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	l := newLauncherWith(be, st)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	s, _ := l.Start(context.Background(), alice, def)
	if err := l.Suspend(context.Background(), "bob", s.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob suspends alice's session: %v", err)
	}
	if _, err := l.Resume(context.Background(), "alice", s.ID); err == nil {
		t.Error("resumed a running session")
	}
	l.Suspend(context.Background(), "alice", s.ID)
	if _, err := l.Resume(context.Background(), "bob", s.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob resumes alice's session: %v", err)
	}
	if err := l.Suspend(context.Background(), "alice", s.ID); err == nil {
		t.Error("suspended a suspended session")
	}
	if len(be.lifecycle) != 2 { // the start, and one stop
		t.Errorf("lifecycle %v", be.lifecycle)
	}
}

// A container that won't stop leaves the session running and reachable.
func TestSuspendThatCantStopStaysRunning(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	l := newLauncherWith(be, st)
	s, _ := l.Start(context.Background(), alice, def)
	be.stopErr = errors.New("daemon busy")
	if err := l.Suspend(context.Background(), "alice", s.ID); err == nil {
		t.Fatal("suspended")
	}
	if !resolves(l, "alice", s.ID) {
		t.Error("not routed after a failed suspend")
	}
	if r, _ := liveRecord(t, st, s.ID); r.State != StateRunning {
		t.Errorf("row %s", r.State)
	}
}

// A failing save step is logged, and the suspend still happens: stopping loses the
// same state either way.
func TestSuspendGoesOnWhenTheSaveStepFails(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	def.Suspend = []string{"save"}
	l := newLauncherWith(be, st)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	s, _ := l.Start(context.Background(), alice, def)
	be.execCode = 1
	if err := l.Suspend(context.Background(), "alice", s.ID); err != nil {
		t.Fatal(err)
	}
	if r, _ := liveRecord(t, st, s.ID); r.State != StateSuspended {
		t.Errorf("row %s", r.State)
	}
}

// A resume whose IDE doesn't come up stops the container again and stays suspended.
func TestFailedResumeStaysSuspended(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	l := newLauncherWith(be, st)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	s, _ := l.Start(context.Background(), alice, def)
	l.Suspend(context.Background(), "alice", s.ID)
	be.exitCode = 1 // exits at once on start
	if _, err := l.Resume(context.Background(), "alice", s.ID); err == nil {
		t.Fatal("resumed")
	}
	got := l.List("alice")
	if len(got) != 1 || got[0].State != StateSuspended || resolves(l, "alice", s.ID) {
		t.Errorf("after a failed resume: %+v", got)
	}
	if r, _ := liveRecord(t, st, s.ID); r.State != StateSuspended {
		t.Errorf("row %s", r.State)
	}
	if last := be.lifecycle[len(be.lifecycle)-1]; last != "stop "+s.ContainerID {
		t.Errorf("lifecycle %v: want it stopped again", be.lifecycle)
	}
}

// Quitting a suspended session starts its container for the IDE's cleanup, then
// removes it.
func TestQuitASuspendedSession(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	def.Cleanup = []string{"rm", "it"}
	l := newLauncherWith(be, st)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	s, _ := l.Start(context.Background(), alice, def)
	l.Suspend(context.Background(), "alice", s.ID)
	if err := l.Quit(context.Background(), "alice", s.ID); err != nil {
		t.Fatal(err)
	}
	if strings.Join(be.lifecycle, "|") != "start "+s.ContainerID+"|stop "+s.ContainerID+"|start "+s.ContainerID {
		t.Errorf("lifecycle %v", be.lifecycle)
	}
	if strings.Join(be.execs, "|") != s.ContainerID+" rm it|remove "+s.ContainerID {
		t.Errorf("execs %v", be.execs)
	}
	if st.EndReason(s.ID) != EndQuit || len(l.List("alice")) != 0 {
		t.Errorf("end %q, listed %d", st.EndReason(s.ID), len(l.List("alice")))
	}
}

// A quit of a suspended session that can't remove it stops it again: it stays
// suspended, in memory and in the store.
func TestFailedQuitOfASuspendedSessionStaysSuspended(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	def.Cleanup = []string{"rm"}
	l := newLauncherWith(be, st)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	s, _ := l.Start(context.Background(), alice, def)
	l.Suspend(context.Background(), "alice", s.ID)
	be.removeErr = errors.New("daemon busy")
	if err := l.Quit(context.Background(), "alice", s.ID); err == nil {
		t.Fatal("quit")
	}
	if got := l.List("alice"); len(got) != 1 || got[0].State != StateSuspended {
		t.Errorf("listed %+v", got)
	}
	if r, _ := liveRecord(t, st, s.ID); r.State != StateSuspended {
		t.Errorf("row %s", r.State)
	}
	if last := be.lifecycle[len(be.lifecycle)-1]; last != "stop "+s.ContainerID {
		t.Errorf("lifecycle %v", be.lifecycle)
	}
}

// While a suspend runs, a quit or a second suspend is refused (busy), and the session
// isn't routed.
func TestSuspendIsExclusive(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	def.Suspend = []string{"save"}
	be.execStarted, be.execRelease = make(chan struct{}, 1), make(chan struct{})
	l := newLauncherWith(be, st)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	s, _ := l.Start(context.Background(), alice, def)
	done := make(chan error, 1)
	go func() { done <- l.Suspend(context.Background(), "alice", s.ID) }()
	<-be.execStarted
	if err := l.Quit(context.Background(), "alice", s.ID); !errors.Is(err, ErrBusy) {
		t.Errorf("quit during suspend: %v", err)
	}
	if err := l.Suspend(context.Background(), "alice", s.ID); !errors.Is(err, ErrBusy) {
		t.Errorf("second suspend: %v", err)
	}
	if resolves(l, "alice", s.ID) {
		t.Error("routed while suspending")
	}
	close(be.execRelease)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// After a restart a suspended session is listed suspended, and resumes on the port it
// was started with.
func TestSuspendedSessionAcrossARestart(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, srv := ideServer(t, 200)
	first := newLauncherWith(be, st)
	first.lookup = func(string) (ide.Definition, error) { return def, nil }
	s, _ := first.Start(context.Background(), alice, def)
	first.Suspend(context.Background(), "alice", s.ID)
	changed := def
	changed.Port++ // an upgrade changed the definition
	l := restarted(be, st, changed)
	if err := l.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := l.List("alice"); len(got) != 1 || got[0].State != StateSuspended {
		t.Fatalf("listed %+v", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := l.Resume(ctx, "alice", s.ID)
	if err != nil || got.Route.Target.String() != srv.URL {
		t.Errorf("resume after restart: %v, %+v", err, got)
	}
	_ = audit.SessionResume
}
