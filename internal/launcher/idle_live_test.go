package launcher

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend/docker"
	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/proxy"
)

// The idle rule against a real RStudio session with the tab closed (validation items
// 2-4 of docs/design/idle.md), the timing shrunk from 4 h / 5 min / 1 min to 30 s /
// 10 s / 2 s:
//
//   - R waiting (Sys.sleep), almost no CPU: the save step refuses, the session stays
//     running and session_idle_skipped is recorded; once the wait ends, the R
//     workspace is still there (atelier-0369a0a-N1: rserver may suspend R to disk on its
//     own then, see below);
//
//   - an R loop on one core: never suspended, the save step not even tried;
//
//   - nothing running: suspended "by idle", through the save step.
//
//     ATELIER_DOCKER_LIVE=1 scripts/test.sh -timeout 20m -run TestLiveRStudioIdle ./internal/launcher/
func TestLiveRStudioIdle(t *testing.T) {
	acct := liveAccount(t)
	defer func(e, w time.Duration) { idleEvery, cpuWindow = e, w }(idleEvery, cpuWindow)
	idleEvery, cpuWindow = 2*time.Second, 10*time.Second
	const timeout = 30 * time.Second

	const netName = "atelier-live-idle-net"
	be := docker.New(docker.DefaultSocket, netName, "")
	t.Cleanup(func() { removeNetwork(netName) })
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	act := proxy.NewActivity()
	rec := &recorder{}
	l := New(be, headerIdentify, Options{Logger: quiet, Store: NewMemStore(), HealthTimeout: 3 * time.Minute,
		Audit: rec, Activity: act, IdleTimeout: timeout})
	front := httptest.NewServer(proxy.New(l, proxy.Options{Logger: quiet, Activity: act}))
	defer front.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Minute)
	defer cancel()

	def := ide.RStudio
	def.IdleSuspend = true
	s, err := l.Start(ctx, acct, def, "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = l.Quit(context.Background(), acct.Name, s.ID) })
	r := connect(t, front.URL, s.ID, acct.Name)
	home := func(name string) string { return filepath.Join(acct.Home, name) }
	stateOf := func(id string) (string, string) {
		got, _ := l.Get(acct.Name, id)
		return got.State, got.SuspendedBy
	}

	// ticks runs the timer every idleEvery for d, or until stop says so.
	ticks := func(d time.Duration, stop func() bool) {
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(idleEvery) {
			l.idleTick(ctx, time.Now())
			if stop != nil && stop() {
				return
			}
		}
	}
	skipped := func() int {
		n := 0
		for _, e := range rec.all() {
			if e.Kind == audit.SessionIdleSkipped && e.Session == s.ID {
				n++
			}
		}
		return n
	}
	rsession := func() bool {
		code, err := be.Exec(ctx, s.ContainerID, []string{"pgrep", "-x", "rsession"})
		return err == nil && code == 0
	}

	// 1. R waiting: the save step refuses (it gives up after 50 s; the wait is longer).
	r.run(`z <- 5`)
	r.run(`writeLines("waiting", file.path(Sys.getenv("HOME"), "w1")); Sys.sleep(150); writeLines("done", file.path(Sys.getenv("HOME"), "w2"))`)
	waitFile(t, home("w1"))
	ticks(3*time.Minute, func() bool { return skipped() > 0 })
	if st, _ := stateOf(s.ID); st != StateRunning || skipped() != 1 {
		t.Fatalf("R waiting: state %s, %d idle_skipped events (want running, 1)", st, skipped())
	}
	// The sleep ends up to 150 s after w1; the refusal came 40-100 s in.
	for end := time.Now().Add(150 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
		if _, err := os.Stat(home("w2")); err == nil {
			break
		}
	}
	if _, err := os.Stat(home("w2")); err != nil {
		t.Fatalf("the R wait never finished (rsession running: %v)", rsession())
	}
	// rserver keeps the refused request: once R is idle it suspends the R session to
	// disk on its own, inside the running container, as its own idle timeout
	// (session-timeout-minutes) would. RStudio has no way to withdraw it and no reliable
	// busy flag to check first (properites/executing stays "1"). What the user needs is
	// that nothing computed is lost: the next page load brings the workspace back.
	time.Sleep(30 * time.Second)
	t.Logf("after the wait, the R session %s", map[bool]string{true: "is still running", false: "suspended itself to disk"}[rsession()])
	r = connect(t, front.URL, s.ID, acct.Name)
	r.run(`writeLines(if (exists("z")) as.character(z) else "gone", file.path(Sys.getenv("HOME"), "z"))`)
	if got := waitFile(t, home("z")); got != "5" {
		t.Fatalf("after the refused save step and the wait, z is %q, want 5", got)
	}

	// 2. An R loop on one core: busy, so no suspend is ever tried.
	execs := skipped()
	r.run(`t0 <- Sys.time(); x <- 0; while (difftime(Sys.time(), t0, units = "secs") < 75) x <- x + 1; writeLines("done", file.path(Sys.getenv("HOME"), "loop"))`)
	ticks(70*time.Second, nil)
	if st, _ := stateOf(s.ID); st != StateRunning || skipped() != execs {
		t.Fatalf("R busy on a core: state %s, idle_skipped %d -> %d", st, execs, skipped())
	}
	waitFile(t, home("loop"))

	// 3. Nothing running and nobody there: suspended by idle, the workspace saved.
	r.run(`y <- 7`)
	start := time.Now()
	ticks(3*time.Minute, func() bool { st, _ := stateOf(s.ID); return st == StateSuspended })
	if st, by := stateOf(s.ID); st != StateSuspended || by != SuspendedByIdle {
		t.Fatalf("quiet: state %s by %q after %v", st, by, time.Since(start).Round(time.Second))
	}
	t.Logf("quiet session suspended %v after the last request", time.Since(start).Round(time.Second))
}
