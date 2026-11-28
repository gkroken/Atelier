package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/proxy"
	"github.com/gkroken/Atelier/internal/session"
)

// fakeBackend keeps containers in memory. Every container "runs" on 127.0.0.1, where
// the test's IDE server listens.
type fakeBackend struct {
	mu      sync.Mutex
	specs   map[string]backend.Spec
	removed []string
	// removedSpecs are the specs of removed containers, in order.
	removedSpecs []backend.Spec
	exitCode     int // when non-zero, containers report as exited
	// inspect, when set, is what Inspect reports for every container.
	inspect *backend.State
	// inspectFails makes that many Inspect calls fail (negative: all of them) with an
	// error other than not-found, as from a busy daemon.
	inspectFails int
	// newestFirst makes List return the most recently created container first
	// (otherwise oldest first).
	newestFirst bool
	// stopped containers report not running; stopErr and startErr make Stop and
	// Start fail.
	stopped           map[string]bool
	stopErr, startErr error
	// lifecycle records Start and Stop calls ("start <id>", "stop <id>").
	lifecycle []string
	n         int
	// execs records Exec calls ("<container> <cmd...>") in order with removals
	// ("remove <container>"); execCode and execErr are what Exec returns.
	execs    []string
	execCode int
	execErr  error
	// execTakes makes Exec take this long, or until its context ends, like a real
	// cleanup; removeErr makes Remove fail. Remove, like Docker, fails on a done context.
	execTakes time.Duration
	removeErr error
	// execStarted, if set, gets a value when an Exec begins; execRelease, if set,
	// holds Exec until it is closed.
	execStarted chan struct{}
	execRelease chan struct{}
	// startHold, if set, holds every Start until it is closed.
	startHold chan struct{}
	// absent images make Create fail with ErrImageNotPresent.
	absent map[string]bool
}

func (f *fakeBackend) Exec(ctx context.Context, id string, cmd []string) (int, error) {
	f.mu.Lock()
	f.execs = append(f.execs, id+" "+strings.Join(cmd, " "))
	takes, code, err := f.execTakes, f.execCode, f.execErr
	started, release := f.execStarted, f.execRelease
	f.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if release != nil {
		<-release
	}
	if takes > 0 {
		select {
		case <-time.After(takes):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return code, err
}

func (f *fakeBackend) List(_ context.Context, label string) ([]backend.Container, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var cs []backend.Container
	for id, s := range f.specs {
		if _, ok := s.Labels[label]; ok {
			cs = append(cs, backend.Container{ID: id, Labels: s.Labels, Running: f.exitCode == 0})
		}
	}
	// IDs are "c<n>", n counting up: order by n.
	n := func(id string) int { v, _ := strconv.Atoi(id[1:]); return v }
	sort.Slice(cs, func(i, j int) bool {
		if f.newestFirst {
			return n(cs[i].ID) > n(cs[j].ID)
		}
		return n(cs[i].ID) < n(cs[j].ID)
	})
	return cs, nil
}

func newFakeBackend() *fakeBackend { return &fakeBackend{specs: map[string]backend.Spec{}} }

func (f *fakeBackend) Create(_ context.Context, s backend.Spec) (string, error) {
	if err := backend.Validate(s); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.absent[s.Image] {
		return "", fmt.Errorf("create container: %s: %w", s.Image, backend.ErrImageNotPresent)
	}
	f.n++
	id := "c" + strconv.Itoa(f.n)
	f.specs[id] = s
	return id, nil
}
func (f *fakeBackend) Start(_ context.Context, id string) error {
	f.mu.Lock()
	hold := f.startHold
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lifecycle = append(f.lifecycle, "start "+id)
	delete(f.stopped, id)
	return f.startErr
}
func (f *fakeBackend) Stop(_ context.Context, id string, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopErr != nil {
		return f.stopErr
	}
	f.lifecycle = append(f.lifecycle, "stop "+id)
	if f.stopped == nil {
		f.stopped = map[string]bool{}
	}
	f.stopped[id] = true
	return nil
}
func (f *fakeBackend) Remove(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removeErr != nil {
		return f.removeErr
	}
	if _, ok := f.specs[id]; !ok {
		return backend.ErrNotFound
	}
	f.removedSpecs = append(f.removedSpecs, f.specs[id])
	delete(f.specs, id)
	f.removed = append(f.removed, id)
	f.execs = append(f.execs, "remove "+id)
	return nil
}
func (f *fakeBackend) Inspect(_ context.Context, id string) (backend.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.specs[id]; !ok {
		return backend.State{}, backend.ErrNotFound
	}
	if f.inspectFails != 0 {
		f.inspectFails--
		return backend.State{}, errors.New("docker: 500: daemon busy")
	}
	if f.inspect != nil {
		return *f.inspect, nil
	}
	if f.exitCode != 0 || f.stopped[id] {
		return backend.State{Running: false, ExitCode: f.exitCode}, nil
	}
	return backend.State{Running: true, IP: "127.0.0.1", Image: "sha256:" + f.specs[id].Image}, nil
}

func (f *fakeBackend) wasRemoved(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.removed, id)
}

func (f *fakeBackend) live() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.specs)
}

// ideServer is the test's IDE: it answers status on every path, and echoes the path.
func ideServer(t *testing.T, status int) (ide.Definition, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, "ide:"+r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	return ide.Definition{
		Name: "fake", Title: "Fake", Image: "fake:1", Port: p,
		Cmd: []string{"serve"}, StripPrefix: true,
		Health: ide.Health{Path: "/", MaxStatus: 399},
	}, srv
}

var alice = Account{Name: "alice", UID: 4321, GID: 4322, Group: "staff", Home: "/home/alice"}

// headerIdentify is a test-only Identify: the user is whatever X-Test-User says.
func headerIdentify(r *http.Request) (string, bool) {
	u := r.Header.Get("X-Test-User")
	return u, u != ""
}

func newLauncher(be backend.Backend) *Launcher {
	return newLauncherWith(be, NewMemStore())
}

func newLauncherWith(be backend.Backend, st Store) *Launcher {
	return New(be, headerIdentify, Options{
		HealthTimeout: 500 * time.Millisecond,
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:         st,
	})
}

func TestStartBuildsTheSpecFromAccountAndDefinition(t *testing.T) {
	be := newFakeBackend()
	def, _ := ideServer(t, 302)
	l := newLauncher(be)
	s, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !session.ValidID(s.ID) || s.Owner != "alice" || s.IDE != "fake" {
		t.Errorf("session = %+v", s)
	}
	spec := be.specs[s.ContainerID]
	if spec.UID != 4321 || spec.GID != 4322 {
		t.Errorf("account = %d:%d", spec.UID, spec.GID)
	}
	if spec.Home != (backend.Mount{Source: "/home/alice", Target: "/home/alice"}) {
		t.Errorf("home = %+v, want the same path inside and out", spec.Home)
	}
	if spec.Image != "fake:1" || !slices.Equal(spec.Cmd, def.Cmd) || spec.Name != "atelier-"+s.ID {
		t.Errorf("spec = %+v", spec)
	}
	files := map[string]string{}
	for _, f := range spec.Files {
		files[f.Path] = string(f.Content)
	}
	if files["/etc/passwd"] != "alice:x:4321:4322::/home/alice:/bin/bash\n" {
		t.Errorf("passwd = %q", files["/etc/passwd"])
	}
	if files["/etc/group"] != "staff:x:4322:alice\n" {
		t.Errorf("group = %q", files["/etc/group"])
	}
	for _, want := range []string{"ATELIER_SESSION_ID=" + s.ID, "ATELIER_PREFIX=/s/" + s.ID, "USER=alice", "HOME=/home/alice"} {
		if !slices.Contains(spec.Env, want) {
			t.Errorf("env lacks %s: %v", want, spec.Env)
		}
	}
	if spec.Labels["atelier.session"] != s.ID || spec.Labels["atelier.owner"] != "alice" {
		t.Errorf("labels = %v", spec.Labels)
	}
	if s.Route.Target.Host != "127.0.0.1:"+strconv.Itoa(def.Port) || !s.Route.StripPrefix {
		t.Errorf("route = %+v", s.Route)
	}
}

// A session that never becomes healthy, or whose container exits, is not registered and
// its container is removed.
func TestStartCleansUpWhenTheIDENeverComesUp(t *testing.T) {
	t.Run("unhealthy", func(t *testing.T) {
		be := newFakeBackend()
		def, _ := ideServer(t, 503)
		l := newLauncher(be)
		if _, err := l.Start(context.Background(), alice, def, ""); err == nil {
			t.Fatal("Start succeeded with an unhealthy IDE")
		}
		if be.live() != 0 || len(be.removed) != 1 || len(l.List("alice")) != 0 {
			t.Errorf("live=%d removed=%v listed=%d", be.live(), be.removed, len(l.List("alice")))
		}
	})
	t.Run("exited", func(t *testing.T) {
		be := newFakeBackend()
		be.exitCode = 1
		def, _ := ideServer(t, 200)
		l := newLauncher(be)
		start := time.Now()
		_, err := l.Start(context.Background(), alice, def, "")
		if err == nil || !strings.Contains(err.Error(), "exited with code 1") {
			t.Fatalf("err = %v", err)
		}
		if time.Since(start) > 250*time.Millisecond {
			t.Errorf("took %v: an exited container should stop the wait at once", time.Since(start))
		}
		if be.live() != 0 {
			t.Error("container left behind")
		}
	})
}

// Bad account values are refused before any container exists.
func TestStartRefusesBadAccounts(t *testing.T) {
	def, _ := ideServer(t, 200)
	for name, mod := range map[string]func(*Account){
		"root":            func(a *Account) { a.UID = 0 },
		"colon in name":   func(a *Account) { a.Name = "a:0:0" },
		"newline in name": func(a *Account) { a.Name = "a\nroot" },
		"colon in group":  func(a *Account) { a.Group = "staff:x:0:" },
		"relative home":   func(a *Account) { a.Home = "home/alice" },
		"root home":       func(a *Account) { a.Home = "/" },
		"colon in home":   func(a *Account) { a.Home = "/home/a:b" },
		"newline in home": func(a *Account) { a.Home = "/home/a\nroot:x:0:0::/:/bin/sh" },
	} {
		t.Run(name, func(t *testing.T) {
			be := newFakeBackend()
			acct := alice
			mod(&acct)
			if _, err := newLauncher(be).Start(context.Background(), acct, def, ""); err == nil {
				t.Fatal("Start succeeded")
			}
			if be.n != 0 {
				t.Errorf("a container was created")
			}
		})
	}
}

func req(user string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	if user != "" {
		r.Header.Set("X-Test-User", user)
	}
	return r
}

// Only the owner resolves their session; everyone else gets the same answer as for a
// session that doesn't exist.
func TestResolveDeniesEveryoneButTheOwner(t *testing.T) {
	def, _ := ideServer(t, 200)
	l := newLauncher(newFakeBackend())
	s, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	if rt, err := l.Resolve(req("alice"), s.ID); err != nil || rt.Target == nil {
		t.Fatalf("owner: %+v %v", rt, err)
	}
	for name, c := range map[string]struct{ user, id string }{
		"another user":    {"bob", s.ID},
		"case variant":    {"Alice", s.ID},
		"not signed in":   {"", s.ID},
		"unknown session": {"alice", session.NewID()},
	} {
		t.Run(name, func(t *testing.T) {
			if rt, err := l.Resolve(req(c.user), c.id); !errors.Is(err, proxy.ErrNoSession) || rt.Target != nil {
				t.Errorf("Resolve = %+v, %v; want ErrNoSession", rt, err)
			}
		})
	}
}

func TestQuitAndListAreOwnerOnly(t *testing.T) {
	def, _ := ideServer(t, 200)
	be := newFakeBackend()
	l := newLauncher(be)
	a, _ := l.Start(context.Background(), alice, def, "")
	bob := Account{Name: "bob", UID: 5000, GID: 5000, Home: "/home/bob"}
	b, _ := l.Start(context.Background(), bob, def, "")

	if got := l.List("alice"); len(got) != 1 || got[0].ID != a.ID {
		t.Errorf("alice lists %v", got)
	}
	if got := l.List("mallory"); len(got) != 0 {
		t.Errorf("mallory lists %v", got)
	}
	if err := l.Quit(context.Background(), "alice", b.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("alice quitting bob's session: %v, want ErrNotFound", err)
	}
	if _, err := l.Resolve(req("bob"), b.ID); err != nil {
		t.Errorf("bob's session gone after alice's attempt: %v", err)
	}
	if err := l.Quit(context.Background(), "alice", a.ID); err != nil {
		t.Fatalf("alice quitting her own: %v", err)
	}
	if !slices.Contains(be.removed, a.ContainerID) || slices.Contains(be.removed, b.ContainerID) {
		t.Errorf("removed = %v", be.removed)
	}
	if _, err := l.Resolve(req("alice"), a.ID); !errors.Is(err, proxy.ErrNoSession) {
		t.Errorf("quit session still resolves: %v", err)
	}
}

// End to end through the real proxy: alice reaches her session, with the prefix
// stripped; bob gets the same 404 as a session that doesn't exist.
func TestThroughTheProxy(t *testing.T) {
	def, _ := ideServer(t, 200)
	l := newLauncher(newFakeBackend())
	s, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(proxy.New(l, proxy.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}))
	defer front.Close()
	get := func(user, path string) (int, string) {
		r, _ := http.NewRequest("GET", front.URL+path, nil)
		if user != "" {
			r.Header.Set("X-Test-User", user)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := get("alice", "/s/"+s.ID+"/x"); code != 200 || body != "ide:/x" {
		t.Errorf("alice: %d %q", code, body)
	}
	codeB, bodyB := get("bob", "/s/"+s.ID+"/x")
	codeN, bodyN := get("bob", "/s/"+session.NewID()+"/x")
	if codeB != 404 || codeB != codeN || bodyB != bodyN {
		t.Errorf("bob on alice's session: %d %q; on a missing one: %d %q; want identical 404s", codeB, bodyB, codeN, bodyN)
	}
	if code, _ := get("", "/s/"+s.ID+"/x"); code != 404 {
		t.Errorf("not signed in: %d", code)
	}
}

// A start the caller cancels says so, not that the IDE was slow (atelier-3b90b60-N1).
func TestCanceledStartSaysCanceled(t *testing.T) {
	def, _ := ideServer(t, 503) // never healthy
	be := newFakeBackend()
	l := New(be, headerIdentify, Options{HealthTimeout: time.Minute, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: NewMemStore()})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := l.Start(ctx, alice, def, "")
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "not healthy") {
		t.Errorf("err = %v, want the caller's context error", err)
	}
	if be.live() != 0 {
		t.Error("container left behind")
	}
}

// For a definition that keeps the prefix, the health check goes to /s/<id>/<path>, the
// path the IDE serves; for one that strips it, to <path>.
func TestHealthPathFollowsStripPrefix(t *testing.T) {
	for _, strip := range []bool{true, false} {
		var paths []string
		var mu sync.Mutex
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			mu.Unlock()
			if strings.HasSuffix(r.URL.Path, "/api") {
				return // 200
			}
			w.WriteHeader(404)
		}))
		_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
		p, _ := strconv.Atoi(port)
		def := ide.Definition{Name: "fake", Title: "Fake", Image: "fake:1", Port: p, Cmd: []string{"x"},
			StripPrefix: strip, Health: ide.Health{Path: "/api", MaxStatus: 299}}
		s, err := newLauncher(newFakeBackend()).Start(context.Background(), alice, def, "")
		srv.Close()
		if err != nil {
			t.Fatalf("strip=%v: %v", strip, err)
		}
		want := "/api"
		if !strip {
			want = "/s/" + s.ID + "/api"
		}
		if len(paths) == 0 || paths[len(paths)-1] != want {
			t.Errorf("strip=%v: health checks went to %v, want %s", strip, paths, want)
		}
	}
}

// Quitting runs the definition's cleanup in the session's own container, before the
// container goes; a failed cleanup is logged and the quit still happens.
func TestQuitRunsTheCleanupFirst(t *testing.T) {
	def, _ := ideServer(t, 200)
	def.Cleanup = []string{"/bin/sh", "-c", "rm -rf it"}
	for _, tc := range []struct {
		name string
		code int
		err  error
	}{
		{"ok", 0, nil},
		{"cleanup exits non-zero", 1, nil},
		{"cleanup fails to run", 0, errors.New("container not running")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			be := newFakeBackend()
			be.execCode, be.execErr = tc.code, tc.err
			l := newLauncher(be)
			s, err := l.Start(context.Background(), alice, def, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := l.Quit(context.Background(), "alice", s.ID); err != nil {
				t.Fatalf("Quit: %v", err)
			}
			want := []string{cleanupExec(t, s.ContainerID, "/bin/sh", "-c", "rm -rf it"), "remove " + s.ContainerID}
			if !slices.Equal(be.execs, want) {
				t.Errorf("calls %q, want %q", be.execs, want)
			}
		})
	}
	// No cleanup in the definition: nothing is run.
	def.Cleanup = nil
	be := newFakeBackend()
	l := newLauncher(be)
	s, _ := l.Start(context.Background(), alice, def, "")
	_ = l.Quit(context.Background(), "alice", s.ID)
	if want := []string{"remove " + s.ContainerID}; !slices.Equal(be.execs, want) {
		t.Errorf("calls %q, want %q", be.execs, want)
	}
}

// cleanupExec is how the fake records a cleanup run in container id: wrapped so that the
// session's other processes are frozen first (atelier-bd91334-N1), then the cleanup.
func cleanupExec(t *testing.T, id string, cmd ...string) string {
	t.Helper()
	w := frozen(cmd)
	if len(w) < 4 || w[0] != "/bin/sh" || w[1] != "-c" || !strings.Contains(w[2], "kill -STOP") ||
		!strings.HasSuffix(w[2], `exec "$@"`) || !slices.Equal(w[4:], cmd) {
		t.Fatalf("the cleanup isn't wrapped to freeze the session first: %q", w)
	}
	return id + " " + strings.Join(w, " ")
}

// A quit whose removal fails resumes the processes the cleanup froze: the session is
// listed again and its owner can go on using it (atelier-bd91334-N1).
func TestFailedQuitThawsTheSession(t *testing.T) {
	def, _ := ideServer(t, 200)
	def.Cleanup = []string{"rm", "it"}
	be := newFakeBackend()
	l := newLauncher(be)
	s, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	be.removeErr = errors.New("daemon busy")
	if err := l.Quit(context.Background(), "alice", s.ID); err == nil {
		t.Fatal("quit succeeded")
	}
	want := []string{cleanupExec(t, s.ContainerID, "rm", "it"), s.ContainerID + " " + strings.Join(thaw, " ")}
	if !slices.Equal(be.execs, want) || !strings.Contains(thaw[2], "kill -CONT") {
		t.Errorf("calls %q, want %q", be.execs, want)
	}
	if got := l.List("alice"); len(got) != 1 || got[0].State != StateRunning {
		t.Errorf("listed %+v", got)
	}
}

// A quit, once begun, finishes even if its caller goes away: a request that times out
// or a browser that disconnects during a slow cleanup must not leave the container
// running with no session pointing at it (atelier-e0eb765-F1).
func TestQuitOutlivesItsCaller(t *testing.T) {
	def, _ := ideServer(t, 200)
	def.Cleanup = []string{"slow"}
	be := newFakeBackend()
	be.execTakes = time.Hour // the cleanup only ends when its own bound does
	l := newLauncher(be)
	l.cleanupTimeout = 200 * time.Millisecond
	s, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := l.Quit(ctx, "alice", s.ID); err != nil {
		t.Fatalf("Quit: %v", err)
	}
	if d := time.Since(start); d < 150*time.Millisecond || d > 2*time.Second {
		t.Errorf("Quit took %s: the cleanup should get its own bound, not the caller's", d)
	}
	if !slices.Contains(be.removed, s.ContainerID) || be.live() != 0 {
		t.Errorf("container not removed: removed %v", be.removed)
	}
	if got := l.List("alice"); len(got) != 0 {
		t.Errorf("still listed: %v", got)
	}
}

// A container that can't be removed stays listed, so it can be quit again later.
func TestQuitThatCantRemoveIsListedAgain(t *testing.T) {
	def, _ := ideServer(t, 200)
	be := newFakeBackend()
	l := newLauncher(be)
	s, _ := l.Start(context.Background(), alice, def, "")
	be.removeErr = errors.New("docker is down")
	if err := l.Quit(context.Background(), "alice", s.ID); err == nil {
		t.Fatal("Quit succeeded without removing the container")
	}
	if got := l.List("alice"); len(got) != 1 || got[0].ID != s.ID {
		t.Fatalf("after a failed removal, alice lists %v", got)
	}
	be.removeErr = nil
	if err := l.Quit(context.Background(), "alice", s.ID); err != nil || be.live() != 0 {
		t.Errorf("second quit: %v, %d containers left", err, be.live())
	}
}

// Shutdown no longer quits sessions (they're adopted after the restart), but it waits
// for a quit already under way: that session is off the list, but its container isn't
// gone until the quit ends (atelier-4aa2689-F1). Other sessions keep running.
func TestDrainWaitsForQuitsUnderWayAndLeavesSessionsRunning(t *testing.T) {
	def, _ := ideServer(t, 200)
	def.Cleanup = []string{"held"}
	be := newFakeBackend()
	be.execStarted, be.execRelease = make(chan struct{}, 1), make(chan struct{})
	l := newLauncher(be)
	s, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	quit := make(chan error, 1)
	go func() { quit <- l.Quit(context.Background(), "alice", s.ID) }()
	<-be.execStarted // the quit is in its cleanup

	drained := make(chan error, 1)
	go func() { drained <- l.Drain(context.Background()) }()
	select {
	case <-drained:
		t.Fatalf("Drain returned while a quit was still running (%d containers left)", be.live())
	case <-time.After(100 * time.Millisecond):
	}
	close(be.execRelease)
	if err := <-quit; err != nil {
		t.Fatalf("Quit: %v", err)
	}
	select {
	case err := <-drained:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Drain didn't return after the quit ended")
	}
	if be.live() != 1 || len(l.List("alice")) != 1 || l.List("alice")[0].ID != other.ID {
		t.Errorf("after Drain: %d containers, listed %v; want only %s, still running", be.live(), l.List("alice"), other.ID)
	}
}

// Drain gives up when its context ends: shutdown is bounded.
func TestDrainIsBounded(t *testing.T) {
	def, _ := ideServer(t, 200)
	def.Cleanup = []string{"held"}
	be := newFakeBackend()
	be.execStarted, be.execRelease = make(chan struct{}, 1), make(chan struct{})
	defer close(be.execRelease)
	l := newLauncher(be)
	s, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	go l.Quit(context.Background(), "alice", s.ID)
	<-be.execStarted
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := l.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Drain = %v, want the deadline", err)
	}
}
