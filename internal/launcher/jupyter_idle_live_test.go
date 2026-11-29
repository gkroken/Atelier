package launcher

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend/docker"
	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/proxy"
)

// The idle rule against a real JupyterLab session (docs/design/idle.md), the timing
// shrunk from 4 h / 5 min / 1 min to 30 s / 10 s / 2 s, with a kernel and a terminal
// open on websockets that answer the server's pings as a browser does:
//
//   - a cell waiting (time.sleep), no CPU: BusyCheck says still working, the session
//     stays running and session_idle_skipped is recorded;
//
//   - a command waiting in the terminal (sleep): the same; and a job detached from a
//     terminal that was then closed (nohup ... &);
//
//   - nothing running, with the open tab's polling (GET /api/contents, /api/kernels,
//     ...) and the pongs going on: suspended "by idle", a whole timeout after the
//     last keystroke in the terminal.
//
//     ATELIER_DOCKER_LIVE=1 scripts/test.sh -timeout 20m -run TestLiveJupyterLabIdle ./internal/launcher/
func TestLiveJupyterLabIdle(t *testing.T) {
	acct := liveAccount(t)
	defer func(e, w time.Duration) { idleEvery, cpuWindow = e, w }(idleEvery, cpuWindow)
	idleEvery, cpuWindow = 2*time.Second, 10*time.Second
	const timeout = 30 * time.Second

	const netName = "atelier-live-jlidle-net"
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

	s, err := l.Start(ctx, acct, ide.JupyterLab, "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = l.Quit(context.Background(), acct.Name, s.ID) })
	home := func(name string) string { return filepath.Join(acct.Home, name) }
	for _, f := range []string{"k1", "k2", "t1", "t2", "d1", "d2"} {
		t.Cleanup(func() { os.Remove(home(f)) })
	}
	stateOf := func() (string, string) {
		got, _ := l.Get(acct.Name, s.ID)
		return got.State, got.SuspendedBy
	}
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
			if e.Kind == audit.SessionIdleSkipped && e.Session == s.ID && e.Detail["why"] == "still working" {
				n++
			}
		}
		return n
	}
	waitFor := func(path string, d time.Duration) {
		t.Helper()
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(time.Second) {
			if _, err := os.Stat(path); err == nil {
				return
			}
		}
		t.Fatalf("%s never appeared", path)
	}

	// The tab: the page (for the _xsrf cookie), a kernel and a terminal.
	c := browser(t, acct.Name)
	prefix := front.URL + "/s/" + s.ID
	resp, err := c.Get(prefix + "/lab")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	xsrf := ""
	for _, ck := range c.Jar.Cookies(resp.Request.URL) {
		if ck.Name == "_xsrf" {
			xsrf = ck.Value
		}
	}
	post := func(path, body string, out any) {
		t.Helper()
		rq, _ := http.NewRequest("POST", prefix+path, strings.NewReader(body))
		rq.Header.Set("Content-Type", "application/json")
		rq.Header.Set("X-XSRFToken", xsrf)
		resp, err := c.Do(rq)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode/100 != 2 || json.Unmarshal(b, out) != nil {
			t.Fatalf("POST %s: %d %.300s", path, resp.StatusCode, b)
		}
	}
	var kernel struct{ ID string }
	post("/api/kernels", `{"name":"python3"}`, &kernel)
	var term struct{ Name string }
	post("/api/terminals", `{}`, &term)
	kconn := browserSocket(t, c, front.URL, "/s/"+s.ID+"/api/kernels/"+kernel.ID+"/channels?session_id=atelier-idle")
	tconn := browserSocket(t, c, front.URL, "/s/"+s.ID+"/terminals/websocket/"+term.Name)
	execute := func(code string) {
		msg, _ := json.Marshal(map[string]any{
			"header": map[string]any{"msg_id": "atelier-" + code[:8], "username": acct.Name, "session": "atelier-idle",
				"msg_type": "execute_request", "version": "5.3", "date": time.Now().UTC().Format(time.RFC3339)},
			"parent_header": map[string]any{}, "metadata": map[string]any{}, "channel": "shell", "buffers": []any{},
			"content": map[string]any{"code": code, "silent": false, "store_history": true,
				"user_expressions": map[string]any{}, "allow_stdin": false, "stop_on_error": true},
		})
		wsWriteText(t, kconn, msg)
	}
	typeIn := func(line string) {
		msg, _ := json.Marshal([]string{"stdin", line + "\r"})
		wsWriteText(t, tconn, msg)
	}

	// 1. A cell waiting, no CPU: still working.
	execute(`import os, time; p = os.path.expanduser("~"); open(p + "/k1", "w").close(); time.sleep(90); open(p + "/k2", "w").close()`)
	waitFor(home("k1"), time.Minute)
	ticks(80*time.Second, func() bool { return skipped() > 0 })
	if st, _ := stateOf(); st != StateRunning || skipped() != 1 {
		t.Fatalf("cell waiting: state %s, %d still-working skips (want running, 1)", st, skipped())
	}
	waitFor(home("k2"), 90*time.Second)

	// 2. A command waiting in the terminal: still working.
	typeIn(`touch ~/t1; sleep 90; touch ~/t2`)
	waitFor(home("t1"), time.Minute)
	ticks(80*time.Second, func() bool { return skipped() > 1 })
	if st, _ := stateOf(); st != StateRunning || skipped() != 2 {
		t.Fatalf("terminal command: state %s, %d still-working skips (want running, 2)", st, skipped())
	}
	waitFor(home("t2"), 90*time.Second)

	// 2b. A job detached from a terminal that has since closed: the init adopts it, and
	// it is still working (atelier-f32d6c7-N2).
	var term2 struct{ Name string }
	post("/api/terminals", `{}`, &term2)
	t2conn := browserSocket(t, c, front.URL, "/s/"+s.ID+"/terminals/websocket/"+term2.Name)
	msg, _ := json.Marshal([]string{"stdin", `nohup sh -c 'touch ~/d1; sleep 90; touch ~/d2' >/dev/null 2>&1 &` + "\r"})
	wsWriteText(t, t2conn, msg)
	waitFor(home("d1"), time.Minute)
	rq, _ := http.NewRequest("DELETE", prefix+"/api/terminals/"+term2.Name, nil)
	rq.Header.Set("X-XSRFToken", xsrf)
	if resp, err := c.Do(rq); err != nil || resp.StatusCode/100 != 2 {
		t.Fatalf("close terminal: %v %v", resp, err)
	}
	// The terminal's shell is gone and the job's sleep is the init's now, so only the
	// PID 1 rule can see it.
	adopted := []string{"/bin/sh", "-c", `p=$(pgrep -f -o "sleep 90") && [ "$(ps -o ppid= -p "$(ps -o ppid= -p "$p" | tr -d ' ')" | tr -d ' ')" = 1 ] || [ "$(ps -o ppid= -p "$p" | tr -d ' ')" = 1 ]`}
	var code int
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
		if code, err = be.Exec(ctx, s.ContainerID, adopted); err == nil && code == 0 {
			break
		}
	}
	if err != nil || code != 0 {
		t.Fatalf("the detached job wasn't adopted by the init (exit %d, %v)", code, err)
	}
	ticks(80*time.Second, func() bool { return skipped() > 2 })
	if st, _ := stateOf(); st != StateRunning || skipped() != 3 {
		t.Fatalf("detached job: state %s, %d still-working skips (want running, 3)", st, skipped())
	}
	waitFor(home("d2"), 90*time.Second)

	// 3. Nothing running; the tab polls and answers pings: suspended by idle.
	pollCtx, stopPolling := context.WithCancel(ctx)
	defer stopPolling()
	go func() {
		for pollCtx.Err() == nil {
			for _, p := range []string{"/api/contents/?content=1", "/api/kernels", "/api/sessions", "/api/terminals", "/api/me"} {
				if r, err := c.Get(prefix + p); err == nil {
					r.Body.Close()
				}
			}
			time.Sleep(2 * time.Second)
		}
	}()
	// A keystroke in the terminal is the user: the clock starts from it, and only a
	// whole timeout of polling and pongs later is the session idle.
	time.Sleep(3 * time.Second)
	typeIn(`true`)
	start := time.Now()
	ticks(3*time.Minute, func() bool { st, _ := stateOf(); return st == StateSuspended })
	stopPolling()
	took := time.Since(start)
	if st, by := stateOf(); st != StateSuspended || by != SuspendedByIdle {
		t.Fatalf("quiet: state %s by %q after %v (last active %v ago)", st, by,
			took.Round(time.Second), time.Since(act.LastActive(s.ID)).Round(time.Second))
	}
	if took < timeout-idleEvery {
		t.Fatalf("suspended %v after a keystroke, before the %v timeout: the keystroke didn't count", took, timeout)
	}
	t.Logf("quiet session suspended %v after the last keystroke, with the tab polling", took.Round(time.Second))
}

// browserSocket opens a websocket like wsDial and keeps it as a browser would: no
// deadline, and every ping answered with a pong; what the server sends is read and
// dropped.
func browserSocket(t *testing.T, c *http.Client, front, path string) net.Conn {
	t.Helper()
	conn, br := wsDial(t, c, front, path)
	conn.SetDeadline(time.Time{})
	go answerPings(conn, br)
	return conn
}

func answerPings(conn net.Conn, br *bufio.Reader) {
	for {
		h := make([]byte, 2)
		if _, err := io.ReadFull(br, h); err != nil {
			return
		}
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126, 127:
			b := make([]byte, map[uint64]int{126: 2, 127: 8}[n])
			if _, err := io.ReadFull(br, b); err != nil {
				return
			}
			n = 0
			for _, x := range b {
				n = n<<8 | uint64(x)
			}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(br, payload); err != nil {
			return
		}
		if h[0]&0x0f == 0x9 { // ping: pong with the same payload, masked
			mask := make([]byte, 4)
			rand.Read(mask)
			f := append([]byte{0x8A, 0x80 | byte(len(payload))}, mask...)
			for i, b := range payload {
				f = append(f, b^mask[i%4])
			}
			if _, err := conn.Write(f); err != nil {
				return
			}
		}
	}
}
