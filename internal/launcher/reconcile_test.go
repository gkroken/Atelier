package launcher

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/ide"
)

// failOn is a Store whose named method fails.
type failOn struct {
	Store
	method string
}

var errStoreDown = errors.New("store down")

func (f failOn) Begin(ctx context.Context, r Record) error {
	if f.method == "Begin" {
		return errStoreDown
	}
	return f.Store.Begin(ctx, r)
}
func (f failOn) Started(ctx context.Context, id, c, i string) error {
	if f.method == "Started" {
		return errStoreDown
	}
	return f.Store.Started(ctx, id, c, i)
}
func (f failOn) Stopping(ctx context.Context, id string) error {
	if f.method == "Stopping" {
		return errStoreDown
	}
	return f.Store.Stopping(ctx, id)
}
func (f failOn) End(ctx context.Context, id, reason, message string) error {
	if f.method == "End" {
		return errStoreDown
	}
	return f.Store.End(ctx, id, reason, message)
}

// restarted is a second Launcher on the same backend and store, as after a restart,
// that knows def by name.
func restarted(be backend.Backend, st Store, def ide.Definition) *Launcher {
	l := newLauncherWith(be, st)
	l.lookup = func(name string) (ide.Definition, error) {
		if name == def.Name {
			return def, nil
		}
		return ide.Definition{}, errors.New("unknown IDE")
	}
	return l
}

func liveRecord(t *testing.T, st *MemStore, id string) (Record, bool) {
	t.Helper()
	rs, err := st.Live(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.ID == id {
			return r, true
		}
	}
	return Record{}, false
}

func TestStartRecordsTheSession(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	s, err := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	r, ok := liveRecord(t, st, s.ID)
	want := Record{ID: s.ID, Owner: "alice", UID: 4321, IDE: "fake", Image: "fake:1", ImageID: "sha256:fake:1",
		ContainerID: s.ContainerID, State: StateRunning, Created: s.Started, Since: r.Since}
	if !ok || r != want || r.Since.Before(s.Started) {
		t.Errorf("record = %+v\nwant %+v", r, want)
	}
}

// No row, no container: a session that can't be recorded isn't created.
func TestStartCreatesNothingWhenItCantRecord(t *testing.T) {
	be := newFakeBackend()
	def, _ := ideServer(t, 200)
	_, err := newLauncherWith(be, failOn{NewMemStore(), "Begin"}).Start(context.Background(), alice, def, "")
	if !errors.Is(err, errStoreDown) || be.n != 0 {
		t.Errorf("Start = %v with %d containers created; want the store error and none", err, be.n)
	}
}

func TestStartThatCantRecordRunningRemovesTheContainer(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	_, err := newLauncherWith(be, failOn{st, "Started"}).Start(context.Background(), alice, def, "")
	if !errors.Is(err, errStoreDown) || be.live() != 0 {
		t.Errorf("Start = %v, %d containers left", err, be.live())
	}
	if rs, _ := st.Live(context.Background()); len(rs) != 0 {
		t.Errorf("rows left live: %+v", rs)
	}
}

func TestFailedStartIsRecorded(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 503) // never healthy
	l := newLauncherWith(be, st)
	if _, err := l.Start(context.Background(), alice, def, ""); err == nil {
		t.Fatal("started")
	}
	if len(be.removed) != 1 {
		t.Fatalf("removed %v", be.removed)
	}
	if rs, _ := st.Live(context.Background()); len(rs) != 0 {
		t.Errorf("rows left live: %+v", rs)
	}
	sid := be.removedSpecs[0].Labels[SessionLabel]
	if got := st.EndReason(sid); got != EndFailed {
		t.Errorf("end reason %q, want %q", got, EndFailed)
	}
}

func TestQuitIsRecorded(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	l := newLauncherWith(be, st)
	s, _ := l.Start(context.Background(), alice, def, "")
	if err := l.Quit(context.Background(), "alice", s.ID); err != nil {
		t.Fatal(err)
	}
	if got := st.EndReason(s.ID); got != EndQuit {
		t.Errorf("end reason %q, want quit", got)
	}
}

// A quit that can't remove the container puts the row back to running, as the
// session is listed again.
func TestQuitThatCantRemoveIsRecordedRunning(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	l := newLauncherWith(be, st)
	s, _ := l.Start(context.Background(), alice, def, "")
	be.removeErr = errors.New("daemon busy")
	if err := l.Quit(context.Background(), "alice", s.ID); err == nil {
		t.Fatal("quit")
	}
	if r, ok := liveRecord(t, st, s.ID); !ok || r.State != StateRunning {
		t.Errorf("record %+v, %v; want running", r, ok)
	}
}

// The user's quit doesn't depend on the database: the container goes, and the next
// startup ends the row it couldn't.
func TestQuitWithTheStoreDownStillQuits(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	s, _ := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	l := newLauncherWith(be, failOn{failOn{st, "Stopping"}, "End"})
	l.sessions[s.ID] = &Session{ID: s.ID, Owner: "alice", ContainerID: s.ContainerID}
	if err := l.Quit(context.Background(), "alice", s.ID); err != nil || be.live() != 0 {
		t.Fatalf("Quit = %v, %d containers", err, be.live())
	}
	// Next startup: no container, so the row ends.
	if err := restarted(be, st, def).Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := st.EndReason(s.ID); got != EndFailed {
		t.Errorf("end reason %q", got)
	}
}

// The #3 done-criterion, with fakes: a session started before a crash is listed and
// reachable by its owner after the restart, and only by its owner.
func TestReconcileAdoptsRunningSessions(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, srv := ideServer(t, 200)
	s, err := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	l := restarted(be, st, def) // the first launcher is gone without quitting
	if err := l.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := l.List("alice")
	if len(got) != 1 || got[0].ID != s.ID || got[0].ContainerID != s.ContainerID || !got[0].Started.Equal(s.Started) {
		t.Fatalf("after restart alice has %+v", got)
	}
	if got[0].Route.Target.String() != srv.URL {
		t.Errorf("route %v, want %s", got[0].Route.Target, srv.URL)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Test-User", "alice")
	if _, err := l.Resolve(req, s.ID); err != nil {
		t.Errorf("alice can't reach her adopted session: %v", err)
	}
	req.Header.Set("X-Test-User", "bob")
	if _, err := l.Resolve(req, s.ID); err == nil {
		t.Error("bob reaches alice's adopted session")
	}
	if be.live() != 1 {
		t.Errorf("%d containers", be.live())
	}
}

// Each kind of leftover, at once.
func TestReconcileRemovesWhatItCantAdopt(t *testing.T) {
	ctx := context.Background()
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	first := newLauncherWith(be, st)
	start := func() *Session {
		s, err := first.Start(ctx, alice, def, "")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	mkContainer := func(labels map[string]string) string {
		spec := backend.Spec{Image: "fake:1", UID: 4321, GID: 4322,
			Home: backend.Mount{Source: "/home/alice", Target: "/home/alice"}, Labels: labels}
		id, err := be.Create(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	keep := start()

	// A container with no row at all.
	stray := mkContainer(map[string]string{SessionLabel: "aaaaaaaaaaaaaaaaaaaaaaaaaa", OwnerLabel: "alice"})
	// A second container claiming keep's session: not the ID the row stored.
	impostor := mkContainer(map[string]string{SessionLabel: keep.ID, OwnerLabel: "alice"})

	// A session whose row ended but whose container stayed.
	ended := start()
	st.End(ctx, ended.ID, EndQuit, "")

	// A row whose container is labelled for another owner: forged, not adopted.
	forged := start()
	be.mu.Lock()
	sp := be.specs[forged.ContainerID]
	sp.Labels = map[string]string{SessionLabel: forged.ID, OwnerLabel: "mallory"}
	be.specs[forged.ContainerID] = sp
	be.mu.Unlock()

	// A crash mid-start: row "starting", container created.
	midStart := "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	st.Begin(ctx, Record{ID: midStart, Owner: "alice", UID: 4321, IDE: "fake", Image: "fake:1", Created: time.Now()})
	midC := mkContainer(map[string]string{SessionLabel: midStart, OwnerLabel: "alice"})

	// A running row whose container is gone.
	gone := start()
	be.mu.Lock()
	delete(be.specs, gone.ContainerID)
	be.mu.Unlock()

	// A quit cut short: row "stopping", container still there.
	cut := start()
	st.Stopping(ctx, cut.ID)

	// A quit cut short after its container went.
	cutGone := start()
	st.Stopping(ctx, cutGone.ID)
	be.mu.Lock()
	delete(be.specs, cutGone.ContainerID)
	be.mu.Unlock()

	l := restarted(be, st, def)
	if err := l.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got := l.List("alice"); len(got) != 1 || got[0].ID != keep.ID {
		t.Errorf("alice has %+v; want only %s", got, keep.ID)
	}
	be.mu.Lock()
	left := len(be.specs)
	_, keptOK := be.specs[keep.ContainerID]
	be.mu.Unlock()
	if left != 1 || !keptOK {
		t.Errorf("%d containers left; want only %s", left, keep.ContainerID)
	}
	for _, c := range []string{stray, impostor, ended.ContainerID, forged.ContainerID, midC, cut.ContainerID} {
		if !be.wasRemoved(c) {
			t.Errorf("container %s not removed", c)
		}
	}
	for id, want := range map[string]string{
		ended.ID: EndQuit, forged.ID: EndOrphan, midStart: EndFailed, gone.ID: EndFailed,
		cut.ID: EndQuit, cutGone.ID: EndQuit,
	} {
		if got := st.EndReason(id); got != want {
			t.Errorf("session %s ended %q, want %q", id, got, want)
		}
	}
	if r, ok := liveRecord(t, st, keep.ID); !ok || r.State != StateRunning {
		t.Errorf("kept session's row: %+v, %v", r, ok)
	}
}

// A second container claiming a session's label is removed and the session's own
// container adopted, whichever the backend lists first: the stored container ID
// decides, not the label.
func TestReconcileAdoptsOnlyTheStoredContainer(t *testing.T) {
	for _, newestFirst := range []bool{false, true} {
		be, st := newFakeBackend(), NewMemStore()
		be.newestFirst = newestFirst
		def, _ := ideServer(t, 200)
		s, _ := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
		impostor, err := be.Create(context.Background(), backend.Spec{Image: "fake:1", UID: 4321, GID: 4322,
			Home:   backend.Mount{Source: "/home/alice", Target: "/home/alice"},
			Labels: map[string]string{SessionLabel: s.ID, OwnerLabel: "alice"}})
		if err != nil {
			t.Fatal(err)
		}
		l := restarted(be, st, def)
		if err := l.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		got := l.List("alice")
		if len(got) != 1 || got[0].ContainerID != s.ContainerID || !be.wasRemoved(impostor) || be.wasRemoved(s.ContainerID) {
			t.Errorf("newestFirst=%v: listed %+v; impostor removed %v, own container removed %v",
				newestFirst, got, be.wasRemoved(impostor), be.wasRemoved(s.ContainerID))
		}
	}
}

// Running is what decides, not just having an address (a paused or restarting
// container can keep one; atelier-ded8461-N1): such a session isn't routed; it's kept
// as suspended.
func TestReconcileDoesntRouteANonRunningContainerWithAnAddress(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	s, _ := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	be.inspect = &backend.State{Running: false, IP: "127.0.0.1"}
	l := restarted(be, st, def)
	if err := l.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertKeptSuspended(t, l, be, st, s)
}

// A running session whose container stopped (a crash mid-suspend, or the IDE died)
// is kept as suspended, files and saved state intact, not removed: Resume brings it
// back.
func TestReconcileKeepsAStoppedContainerAsSuspended(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	s, _ := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	be.exitCode = 137
	l := restarted(be, st, def)
	if err := l.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertKeptSuspended(t, l, be, st, s)
}

// assertKeptSuspended: listed as suspended, not routed, container kept, row suspended.
func assertKeptSuspended(t *testing.T, l *Launcher, be *fakeBackend, st *MemStore, s *Session) {
	t.Helper()
	got := l.List("alice")
	if len(got) != 1 || got[0].ID != s.ID || got[0].State != StateSuspended {
		t.Fatalf("listed %+v; want %s suspended", got, s.ID)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Test-User", "alice")
	if _, err := l.Resolve(req, s.ID); err == nil {
		t.Error("a suspended session is routed")
	}
	if be.wasRemoved(s.ContainerID) {
		t.Error("its container was removed")
	}
	if r, ok := liveRecord(t, st, s.ID); !ok || r.State != StateSuspended {
		t.Errorf("row %+v, %v; want suspended", r, ok)
	}
}

// An unknown IDE (a definition removed in an upgrade) can't be routed: removed.
func TestReconcileDoesntAdoptAnUnknownIDE(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	s, _ := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	other := def
	other.Name = "renamed"
	l := restarted(be, st, other)
	if err := l.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(l.List("alice")) != 0 || be.live() != 0 || st.EndReason(s.ID) != EndOrphan {
		t.Errorf("listed %d, %d containers, ended %q", len(l.List("alice")), be.live(), st.EndReason(s.ID))
	}
}

// A cut-short quit is finished with the definition's cleanup, as a normal quit, even
// past a Docker blip (atelier-553d753-N1).
func TestReconcileFinishesAQuitWithItsCleanup(t *testing.T) {
	fastRetries(t)
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	def.Cleanup = []string{"rm", "it"}
	s, _ := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	st.Stopping(context.Background(), s.ID)
	be.inspectFails = 1
	if err := restarted(be, st, def).Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{cleanupExec(t, s.ContainerID, "rm", "it"), "remove " + s.ContainerID}
	if strings.Join(be.execs, "|") != strings.Join(want, "|") {
		t.Errorf("execs %v, want %v", be.execs, want)
	}
}

// A container that won't go keeps its row live, so the next startup tries again.
func TestReconcileLeavesARowLiveWhenItCantRemove(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	s, _ := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	be.removeErr = errors.New("daemon busy")
	other := def
	other.Name = "renamed" // not resumable: removed, which fails
	l := restarted(be, st, other)
	if err := l.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := liveRecord(t, st, s.ID); !ok || len(l.List("alice")) != 0 {
		t.Errorf("row live %v, listed %d; want live and not listed", ok, len(l.List("alice")))
	}
}
func TestReconcileFailsWhenTheStoreIsDown(t *testing.T) {
	st := NewMemStore()
	st.Fail = errStoreDown
	if err := newLauncherWith(newFakeBackend(), st).Reconcile(context.Background()); !errors.Is(err, errStoreDown) {
		t.Errorf("Reconcile = %v", err)
	}
}

// fastRetries shortens Reconcile's Inspect retries for the test.
func fastRetries(t *testing.T) {
	old := inspectTries
	inspectTries = []time.Duration{0, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { inspectTries = old })
}

// Not knowing isn't "not resumable": when Docker can't say how a session's container
// is, startup fails and leaves the container and the row alone, to be retried
// (atelier-ff3a68a-F1).
func TestReconcileKeepsASessionItCantInspect(t *testing.T) {
	fastRetries(t)
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	s, _ := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	be.inspectFails = -1
	l := restarted(be, st, def)
	err := l.Reconcile(context.Background())
	if err == nil || !strings.Contains(err.Error(), s.ID) || !strings.Contains(err.Error(), "docker rm -f "+s.ContainerID) {
		t.Errorf("Reconcile = %v, want an error naming the session and how to give up on it", err)
	}
	if be.live() != 1 || be.wasRemoved(s.ContainerID) {
		t.Errorf("container removed (%d left)", be.live())
	}
	if r, ok := liveRecord(t, st, s.ID); !ok || r.State != StateRunning {
		t.Errorf("row %+v, %v; want running", r, ok)
	}
	// Once Docker answers, the next start adopts it.
	be.inspectFails = 0
	l = restarted(be, st, def)
	if err := l.Reconcile(context.Background()); err != nil || len(l.List("alice")) != 1 {
		t.Errorf("after Docker recovers: %v, listed %d", err, len(l.List("alice")))
	}
}

// A blip is retried within the same start.
func TestReconcileRetriesInspect(t *testing.T) {
	fastRetries(t)
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	be.inspectFails = len(inspectTries) - 1
	l := restarted(be, st, def)
	if err := l.Reconcile(context.Background()); err != nil || len(l.List("alice")) != 1 {
		t.Errorf("Reconcile = %v, listed %d; want adopted after retries", err, len(l.List("alice")))
	}
}

// A session is routed as it was started, even if an upgrade changed the IDE's port
// or prefix handling since (atelier-ff3a68a-N1).
func TestAdoptedRouteIsAsStarted(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, srv := ideServer(t, 200)
	s, _ := newLauncherWith(be, st).Start(context.Background(), alice, def, "")
	changed := def
	changed.Port = def.Port + 1
	changed.StripPrefix = !def.StripPrefix
	l := restarted(be, st, changed)
	if err := l.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := l.List("alice")
	if len(got) != 1 || got[0].Route.Target.String() != srv.URL || got[0].Route.StripPrefix != def.StripPrefix {
		t.Errorf("adopted route %+v; want %s, strip %v as started", got, srv.URL, def.StripPrefix)
	}
	if got[0].ID != s.ID {
		t.Errorf("adopted %s", got[0].ID)
	}
}

type recorder struct {
	mu     sync.Mutex
	events []audit.Event
}

func (r *recorder) Record(e audit.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *recorder) kinds(session string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		if e.Session == session {
			out = append(out, e.Kind+":"+e.Account+":"+e.Detail["reason"])
		}
	}
	return out
}

// What startup did to each session is in the audit log: adopted, leftover container
// removed, ended (and why).
func TestReconcileIsAudited(t *testing.T) {
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	first := newLauncherWith(be, st)
	kept, _ := first.Start(context.Background(), alice, def, "")
	gone, _ := first.Start(context.Background(), alice, def, "")
	be.mu.Lock()
	delete(be.specs, gone.ContainerID)
	be.mu.Unlock()
	stray, _ := be.Create(context.Background(), backend.Spec{Image: "fake:1", UID: 4321, GID: 4322,
		Home:   backend.Mount{Source: "/home/alice", Target: "/home/alice"},
		Labels: map[string]string{SessionLabel: "aaaaaaaaaaaaaaaaaaaaaaaaaa", OwnerLabel: "alice"}})
	_ = stray

	rec := &recorder{}
	l := restarted(be, st, def)
	l.opts.Audit = rec
	if err := l.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	for sid, want := range map[string]string{
		kept.ID:                      "session_adopted:alice:",
		gone.ID:                      "session_ended:alice:failed",
		"aaaaaaaaaaaaaaaaaaaaaaaaaa": "container_removed:alice:",
	} {
		if got := rec.kinds(sid); len(got) != 1 || got[0] != want {
			t.Errorf("session %s: %v, want [%s]", sid, got, want)
		}
	}
}

func TestFailedStartIsAudited(t *testing.T) {
	be := newFakeBackend()
	def, _ := ideServer(t, 503) // never healthy
	l := newLauncherWith(be, NewMemStore())
	rec := &recorder{}
	l.opts.Audit = rec
	l.Start(context.Background(), alice, def, "")
	sid := be.removedSpecs[0].Labels[SessionLabel]
	if got := rec.kinds(sid); len(got) != 1 || got[0] != "session_start_failed:alice:" {
		t.Errorf("events %v", got)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.events[0].Detail["error"] == "" {
		t.Error("no error in the event")
	}
}

// Two Ateliers on one Docker host, each with its own database: neither removes the
// other's sessions at startup, and each still settles its own leftovers.
func TestReconcileLeavesAnotherInstancesContainers(t *testing.T) {
	ctx := context.Background()
	be := newFakeBackend()
	def, _ := ideServer(t, 200)
	stA, stB := NewMemStore(), NewMemStore()
	a := newLauncherWith(be, stA)
	a.opts.Instance = "aaaa"
	b := newLauncherWith(be, stB)
	b.opts.Instance = "bbbb"
	sa, err := a.Start(ctx, alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := b.Start(ctx, alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	be.mu.Lock()
	if got := be.specs[sa.ContainerID].Labels[InstanceLabel]; got != "aaaa" {
		t.Errorf("A's container is labelled instance %q", got)
	}
	be.mu.Unlock()
	mk := func(labels map[string]string) string {
		id, err := be.Create(ctx, backend.Spec{Image: "fake:1", UID: 4321, GID: 4322,
			Home: backend.Mount{Source: "/home/alice", Target: "/home/alice"}, Labels: labels})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// B's leftover (no row in B's store), and a container from before instance labels
	// that neither store knows: both left alone by A.
	bStray := mk(map[string]string{SessionLabel: "cccccccccccccccccccccccccc", OwnerLabel: "alice", InstanceLabel: "bbbb"})
	legacy := mk(map[string]string{SessionLabel: "dddddddddddddddddddddddddd", OwnerLabel: "alice"})
	// A's own leftover: removed.
	aStray := mk(map[string]string{SessionLabel: "eeeeeeeeeeeeeeeeeeeeeeeeee", OwnerLabel: "alice", InstanceLabel: "aaaa"})

	ra := restarted(be, stA, def)
	ra.opts.Instance = "aaaa"
	if err := ra.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got := ra.List("alice"); len(got) != 1 || got[0].ID != sa.ID {
		t.Fatalf("A adopted %+v, want only %s", got, sa.ID)
	}
	exists := func(id string) bool {
		be.mu.Lock()
		defer be.mu.Unlock()
		_, ok := be.specs[id]
		return ok
	}
	for name, id := range map[string]string{"B's session": sb.ContainerID, "B's leftover": bStray, "the unlabelled stranger": legacy} {
		if !exists(id) {
			t.Errorf("A's startup removed %s", name)
		}
	}
	if exists(aStray) {
		t.Error("A's startup kept its own leftover")
	}
	if recs, _ := stB.Live(ctx); len(recs) != 1 {
		t.Errorf("B's store has %d live rows", len(recs))
	}
}

// A container started before instance labels, with a live row here, is still
// adopted after the upgrade.
func TestReconcileAdoptsAnUnlabelledContainerWithARow(t *testing.T) {
	ctx := context.Background()
	be, st := newFakeBackend(), NewMemStore()
	def, _ := ideServer(t, 200)
	s, err := newLauncherWith(be, st).Start(ctx, alice, def, "") // no instance: no label
	if err != nil {
		t.Fatal(err)
	}
	l := restarted(be, st, def)
	l.opts.Instance = "aaaa"
	if err := l.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got := l.List("alice"); len(got) != 1 || got[0].ID != s.ID {
		t.Fatalf("after the upgrade alice has %+v", got)
	}
}
