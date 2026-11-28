package launcher

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/backend/docker"
	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/proxy"
)

// rstudio drives RStudio's own RPC through the proxy, as its browser client does.
type rstudio struct {
	t                   *testing.T
	c                   *http.Client
	base, csrf, id, ver string
}

// connect loads the main page and calls client_init, which starts (or resumes) the R
// session.
func connect(t *testing.T, front, sid, user string) *rstudio {
	t.Helper()
	r := &rstudio{t: t, c: browser(t, user), base: front + "/s/" + sid + "/"}
	resp, err := r.c.Get(r.base)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	u, _ := url.Parse(r.base)
	for _, ck := range r.c.Jar.Cookies(u) {
		if ck.Name == "rs-csrf-token" {
			r.csrf = ck.Value
		}
	}
	var init struct {
		Result struct {
			ClientID string `json:"clientId"`
			Version  string `json:"client_version"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(r.rpc("client_init", "[]")), &init); err != nil || init.Result.ClientID == "" {
		t.Fatalf("client_init: %v", err)
	}
	r.id, r.ver = init.Result.ClientID, init.Result.Version
	return r
}

func (r *rstudio) rpc(method, params string) string {
	r.t.Helper()
	body := `{"method":"` + method + `","params":` + params + `,"clientId":"` + r.id + `","clientVersion":"` + r.ver + `"}`
	rq, _ := http.NewRequest("POST", r.base+"rpc/"+method, strings.NewReader(body))
	rq.Header.Set("Content-Type", "application/json")
	rq.Header.Set("X-RS-CSRF-Token", r.csrf)
	resp, err := r.c.Do(rq)
	if err != nil {
		r.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || strings.Contains(string(b), `"error"`) {
		r.t.Fatalf("%s: %d %.300s", method, resp.StatusCode, b)
	}
	return string(b)
}

// run types code at the R console.
func (r *rstudio) run(code string) {
	r.t.Helper()
	js, _ := json.Marshal(code)
	r.rpc("console_input", "["+string(js)+`,"",0]`)
}

// waitFile waits for a file the R session writes into the home.
func waitFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return strings.TrimSpace(string(b))
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
	return ""
}

// The #5 done-criterion, live: a variable set in RStudio's R session survives a
// suspend (the container stopped, memory freed) and a resume, and the suspend doesn't
// wait out the stop timeout (rserver as PID 1 used to ignore SIGTERM,
// atelier-10f7686-N1).
//
//	ATELIER_DOCKER_LIVE=1 scripts/test.sh -run TestLiveRStudioSuspend ./internal/launcher/
func TestLiveRStudioSuspendKeepsTheWorkspace(t *testing.T) {
	acct := liveAccount(t)
	const netName = "atelier-live-suspend-net"
	be := docker.New(docker.DefaultSocket, netName, "")
	t.Cleanup(func() { removeNetwork(netName) })
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	l := New(be, headerIdentify, Options{Logger: quiet, Store: NewMemStore(), HealthTimeout: 2 * time.Minute})
	front := httptest.NewServer(proxy.New(l, proxy.Options{Logger: quiet}))
	defer front.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	s, err := l.Start(ctx, acct, ide.RStudio, "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = l.Quit(context.Background(), acct.Name, s.ID) })
	r := connect(t, front.URL, s.ID, acct.Name)
	r.run("x <- 42")
	r.run(`writeLines("set", file.path(Sys.getenv("HOME"), "before"))`)
	waitFile(t, filepath.Join(acct.Home, "before"))

	start := time.Now()
	if err := l.Suspend(ctx, acct.Name, s.ID); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	took := time.Since(start)
	if st, err := be.Inspect(ctx, s.ContainerID); err != nil || st.Running {
		t.Fatalf("after suspend the container runs: %+v, %v", st, err)
	}
	if took > suspendHookTimeout {
		t.Errorf("suspend took %v", took)
	}

	start = time.Now()
	if _, err := l.Resume(ctx, acct.Name, s.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	resumed := time.Since(start)
	r = connect(t, front.URL, s.ID, acct.Name) // a new page load, as after a resume
	r.run(`writeLines(if (exists("x")) as.character(x) else "gone", file.path(Sys.getenv("HOME"), "after"))`)
	if got := waitFile(t, filepath.Join(acct.Home, "after")); got != "42" {
		t.Errorf("after suspend and resume x is %q, want 42", got)
	}
	t.Logf("suspend %v, resume to healthy %v", took.Round(time.Millisecond), resumed.Round(time.Millisecond))
}
