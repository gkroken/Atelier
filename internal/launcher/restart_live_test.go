package launcher_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/user"
	"strconv"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/backend/docker"
	"github.com/gkroken/Atelier/internal/db"
	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/launcher"
)

// The spine #3 done-criterion, live: Atelier starts an RStudio session, dies without
// quitting it, and a new Atelier on the same database lists it, reaches it, and
// removes a session container nothing knows about.
//
//	ATELIER_DOCKER_LIVE=1 scripts/db-test.sh -run TestLiveRestart ./internal/launcher/
//
// It needs the rocker/rstudio:4.5 image on this host (never pulled).
func TestLiveRestartAdoptsSessionsAndRemovesOrphans(t *testing.T) {
	if os.Getenv("ATELIER_DOCKER_LIVE") == "" {
		t.Skip("set ATELIER_DOCKER_LIVE=1 to run against the local Docker daemon")
	}
	admin := os.Getenv("ATELIER_TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("ATELIER_TEST_DATABASE_URL not set (scripts/db-test.sh sets it)")
	}
	if os.Getuid() == 0 {
		t.Skip("run as a non-root user: sessions never run as root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// A database of its own.
	root, err := db.Open(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	rand.Read(b)
	name := "atelier_live_" + hex.EncodeToString(b)
	if _, err := root.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		root.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		root.Close()
	})
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	pool, err := db.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	def := ide.RStudio
	netName := "atelier-livetest-restart"
	be := docker.New(docker.DefaultSocket, netName, "")
	t.Cleanup(func() { _ = be.RemoveNetwork(context.Background()) })
	if _, err := be.List(ctx, launcher.SessionLabel); err != nil {
		t.Skipf("no Docker: %v", err)
	}

	me, _ := user.Current()
	uid, _ := strconv.Atoi(me.Uid)
	gid, _ := strconv.Atoi(me.Gid)
	acct := launcher.Account{Name: me.Username, UID: uid, GID: gid, Home: t.TempDir()}
	identify := func(r *http.Request) (string, bool) { u := r.Header.Get("X-Test-User"); return u, u != "" }
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	newLauncher := func() *launcher.Launcher {
		return launcher.New(be, identify, launcher.Options{Logger: quiet, Store: db.NewSessions(pool), HealthTimeout: 2 * time.Minute})
	}

	// First Atelier: start a session, then "crash" (drop the launcher, no quit).
	first := newLauncher()
	if err := first.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := first.Start(ctx, acct, def, "")
	if errors.Is(err, backend.ErrImageNotPresent) {
		t.Skipf("%s isn't on this host", def.Image)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Remove(context.Background(), s.ContainerID) })

	// A container that claims to be a session, which no row knows.
	stray, err := be.Create(ctx, backend.Spec{
		Image: def.Image, UID: uid, GID: gid,
		Home:       backend.Mount{Source: acct.Home, Target: acct.Home},
		Entrypoint: []string{"/bin/sh", "-c"}, Cmd: []string{"exec sleep 600"},
		Labels: map[string]string{launcher.SessionLabel: "aaaaaaaaaaaaaaaaaaaaaaaaaa", launcher.OwnerLabel: acct.Name},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Remove(context.Background(), stray) })
	if err := be.Start(ctx, stray); err != nil {
		t.Fatal(err)
	}

	// Second Atelier.
	second := newLauncher()
	if err := second.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	got := second.List(acct.Name)
	if len(got) != 1 || got[0].ID != s.ID || got[0].ContainerID != s.ContainerID {
		t.Fatalf("after the restart %s has %+v; want session %s", acct.Name, got, s.ID)
	}
	if _, err := be.Inspect(ctx, stray); !errors.Is(err, backend.ErrNotFound) {
		t.Errorf("the stray container is still there: %v", err)
	}

	// Reachable through the second Atelier's resolver, by its owner only.
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Test-User", acct.Name)
	route, err := second.Resolve(req, s.ID)
	if err != nil {
		t.Fatalf("owner can't reach the adopted session: %v", err)
	}
	// As the launcher's health check: redirects (RStudio's to the session prefix,
	// which only the proxy serves) aren't followed.
	noRedirect := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Get(route.Target.String() + def.Health.Path)
	if err != nil {
		t.Fatalf("the adopted RStudio doesn't answer: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode > def.Health.MaxStatus {
		t.Errorf("the adopted RStudio answers %d", resp.StatusCode)
	}
	req.Header.Set("X-Test-User", "someone-else")
	if _, err := second.Resolve(req, s.ID); err == nil {
		t.Error("another user reaches the adopted session")
	}

	// And quitting it there ends it for good.
	if err := second.Quit(ctx, acct.Name, s.ID); err != nil {
		t.Fatal(err)
	}
	live, err := db.NewSessions(pool).Live(ctx)
	if err != nil || len(live) != 0 {
		t.Errorf("live rows after quit: %+v, %v", live, err)
	}
}
