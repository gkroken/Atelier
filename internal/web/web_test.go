package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/auth/pam"
	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/launcher"
	"github.com/gkroken/Atelier/internal/login"
	"github.com/gkroken/Atelier/internal/proxy"
)

const (
	mainHost     = "atelier.test:8443"
	sessionsHost = "sessions.atelier.test:8443"
	mainOrigin   = "https://" + mainHost
	sessOrigin   = "https://" + sessionsHost
)

// fakePAM knows a few users; it returns the name as typed, as pam_sss does.
type fakePAM struct {
	mu    sync.Mutex
	calls int
}

func (p *fakePAM) Check(_ context.Context, user, password string) (string, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	switch {
	case user == "alice" && password == "pw-a", user == "bob" && password == "pw-b", user == "renamed" && password == "pw-r":
		if user == "renamed" {
			return "bob", nil // a module mapping the name to another account
		}
		return user, nil
	case user == "disabled" && password == "pw-d":
		return "", pam.ErrAccount
	case user == "down":
		return "", pam.ErrUnavailable
	}
	return "", pam.ErrAuth
}

// accounts canonicalises like SSSD with case_sensitive = false and a domain suffix.
func accounts(name string) (account.Account, error) {
	var a account.Account
	n := strings.ToLower(name)
	n = strings.TrimPrefix(strings.TrimSuffix(strings.TrimSuffix(n, "@corp.example.com"), "@corp"), `corp\`)
	switch n {
	case "alice":
		a.Name, a.UID = "alice", 1001
	case "bob":
		a.Name, a.UID = "bob", 1002
	case "disabled", "down", "renamed":
		a.Name, a.UID = n, 1003
	case "refused":
		return a, fmt.Errorf("%w: refused (account ID 999)", account.ErrRefused)
	case "nss-down":
		return a, errors.New("sssd: timed out")
	default:
		return a, account.ErrNoAccount
	}
	a.GID, a.Home = a.UID, "/home/"+a.Name
	return a, nil
}

// Output is the container log the admin output page shows: markup and an escape code
// that must come out as text.
func (b *runningBackend) Output(context.Context, string, int) ([]byte, error) {
	return []byte("\x1b[31m<script>alert(1)</script>\x1b[0m\nready\n"), nil
}

// runningBackend "runs" every container on 127.0.0.1, where the test's IDE listens.
type runningBackend struct {
	mu       sync.Mutex
	creates  int
	execCode int           // what Exec (the IDE's suspend step) exits with
	execHold chan struct{} // if set, Exec waits for it to close
	exitCode int           // if set, containers report exited with it
}

func (b *runningBackend) Create(context.Context, backend.Spec) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.creates++
	return "c" + strconv.Itoa(b.creates), nil
}
func (b *runningBackend) Start(context.Context, string) error               { return nil }
func (b *runningBackend) Stop(context.Context, string, time.Duration) error { return nil }
func (b *runningBackend) Remove(context.Context, string) error              { return nil }
func (b *runningBackend) Exec(context.Context, string, []string) (int, error) {
	b.mu.Lock()
	hold, code := b.execHold, b.execCode
	b.mu.Unlock()
	if hold != nil {
		<-hold
	}
	return code, nil
}
func (b *runningBackend) List(context.Context, string) ([]backend.Container, error) {
	return nil, nil
}
func (b *runningBackend) Inspect(context.Context, string) (backend.State, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.exitCode != 0 {
		return backend.State{ExitCode: b.exitCode}, nil
	}
	return backend.State{Running: true, IP: "127.0.0.1"}, nil
}

type env struct {
	t       *testing.T
	front   *Front
	pam     *fakePAM
	be      *runningBackend
	l       *launcher.Launcher
	slept   []time.Duration
	ideGot  []string // Cookie headers the IDE received
	audit   *recorder
	policy  *policy
	history *history
}

// policy grants each user what grants says; no entry, no limits.
type policy struct {
	mu       sync.Mutex
	grants   map[string]launcher.Grant
	err      error
	admins   map[string]bool
	adminErr error
}

func (p *policy) Admin(_ context.Context, user string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.admins[user], p.adminErr
}

func (p *policy) Grant(_ context.Context, user string) (launcher.Grant, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.grants[user], p.err
}

// recorder keeps audit events.
type recorder struct {
	mu     sync.Mutex
	events []audit.Event
}

func (r *recorder) Record(e audit.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *recorder) all() []audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]audit.Event(nil), r.events...)
}

func newEnv(t *testing.T, opts ...func(*launcher.Options)) *env {
	t.Helper()
	return newEnvWith(t, nil, opts...)
}

// newEnvWith is newEnv with the launcher starting sessions from images (nil: the
// definition's own image).
func newEnvWith(t *testing.T, images *launcher.Catalogue, opts ...func(*launcher.Options)) *env {
	t.Helper()
	e := &env{t: t, pam: &fakePAM{}, be: &runningBackend{}, audit: &recorder{}, policy: &policy{grants: map[string]launcher.Grant{}}, history: &history{}}
	var mu sync.Mutex
	ideSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		mu.Lock()
		e.ideGot = append(e.ideGot, strings.Join(r.Header.Values("Cookie"), "; "))
		mu.Unlock()
		io.WriteString(w, "IDE page")
	}))
	t.Cleanup(ideSrv.Close)
	port, _ := strconv.Atoi(ideSrv.URL[strings.LastIndex(ideSrv.URL, ":")+1:])
	fake := ide.Definition{
		Name: "fake", Title: "Fake", Image: "fake:1", Port: port, Cmd: []string{"x"},
		StripPrefix: true, Health: ide.Health{Path: "/health", MaxStatus: 299},
		Suspend: []string{"save"}, IdleSuspend: true,
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := login.New()
	lookup := func(name string) (ide.Definition, error) {
		if name == "fake" {
			return fake, nil
		}
		return ide.Definition{}, errors.New("unknown")
	}
	lo := launcher.Options{Logger: quiet, Store: launcher.NewMemStore(), Audit: e.audit, Lookup: lookup, Policy: e.policy, Images: images, History: e.history,
		Activity: proxy.NewActivity(), IdleTimeout: 4 * time.Hour, KeepRunningMax: 7 * 24 * time.Hour}
	for _, o := range opts {
		o(&lo)
	}
	e.l = launcher.New(e.be, Identify(store), lo)
	e.front = New(Options{
		MainHost: mainHost, SessionsHost: sessionsHost, HTTPS: true,
		Launcher: e.l, Logins: store, Password: e.pam, Accounts: accounts, Logger: quiet, Audit: e.audit,
		IDEs:      func() []string { return []string{"fake"} },
		LookupIDE: lookup,
	})
	e.front.sleep = func(d time.Duration) { e.slept = append(e.slept, d) }
	return e
}

// browser keeps cookies per host, like a real one with host-only cookies, and sends
// the fetch metadata a browser sends for its own same-origin form posts.
type browser struct {
	e    *env
	jar  map[string]map[string]string
	addr string
}

func (e *env) browser() *browser {
	return &browser{e: e, jar: map[string]map[string]string{}, addr: "192.0.2.10:5555"}
}

func (b *browser) do(method, rawURL string, form url.Values, headers map[string]string) *httptest.ResponseRecorder {
	b.e.t.Helper()
	u, _ := url.Parse(rawURL)
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, rawURL, body)
	r.RemoteAddr = b.addr
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if method == http.MethodPost {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	for k, v := range headers {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	for name, v := range b.jar[u.Host] {
		r.AddCookie(&http.Cookie{Name: name, Value: v})
	}
	w := httptest.NewRecorder()
	b.e.front.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if b.jar[u.Host] == nil {
			b.jar[u.Host] = map[string]string{}
		}
		if c.MaxAge < 0 {
			delete(b.jar[u.Host], c.Name)
		} else {
			b.jar[u.Host][c.Name] = c.Value
		}
	}
	return w
}

func (b *browser) signIn(user, password string) *httptest.ResponseRecorder {
	return b.do("POST", mainOrigin+"/signin", url.Values{"user": {user}, "password": {password}}, nil)
}

// open follows the main host's /open/<id> through the ticket to the IDE page.
func (b *browser) open(id string) *httptest.ResponseRecorder {
	b.e.t.Helper()
	w := b.do("GET", mainOrigin+"/open/"+id, nil, nil)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), sessOrigin+enterPath+"?ticket=") {
		return w
	}
	w = b.do("GET", w.Header().Get("Location"), nil, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/s/"+id+"/" {
		b.e.t.Fatalf("enter: %d to %q", w.Code, w.Header().Get("Location"))
	}
	return b.do("GET", sessOrigin+"/s/"+id+"/", nil, nil)
}

func (e *env) start(b *browser) string {
	e.t.Helper()
	w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}}, nil)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/open/") {
		e.t.Fatalf("start: %d %q %s", w.Code, loc, w.Body)
	}
	return strings.TrimPrefix(loc, "/open/")
}

func TestSignInStartOpen(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	if w := b.do("GET", mainOrigin+"/", nil, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" {
		t.Fatalf("home without sign-in: %d %q", w.Code, w.Header().Get("Location"))
	}
	w := b.signIn("alice", "pw-a")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("sign-in: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	c := w.Result().Cookies()[0]
	if c.Name != MainCookie || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
		t.Errorf("main cookie %+v", c)
	}
	if len(e.slept) != 0 {
		t.Errorf("a successful sign-in was delayed: %v", e.slept)
	}
	id := e.start(b)
	if w := b.do("GET", mainOrigin+"/", nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "/open/"+id) || !strings.Contains(w.Body.String(), `<span class="who">alice</span>`) {
		t.Fatalf("home: %d %s", w.Code, w.Body)
	}
	e.ideGot = nil
	w = b.open(id)
	if w.Code != 200 || w.Body.String() != "IDE page" {
		t.Fatalf("IDE through the sessions host: %d %s", w.Code, w.Body)
	}
	// The sessions host's cookie is its own, and neither Atelier cookie reaches the IDE.
	if b.jar[sessionsHost][SessionsCookie] == "" || b.jar[sessionsHost][SessionsCookie] == b.jar[mainHost][MainCookie] {
		t.Errorf("cookies: %v", b.jar)
	}
	if len(e.ideGot) != 1 || e.ideGot[0] != "" {
		t.Errorf("IDE received cookies %q", e.ideGot)
	}
}

// The deny cases: another signed-in user reaches neither the session, its ticket, its
// listing, nor its quit button.
func TestAnotherUserIsDenied(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.browser(), e.browser()
	alice.signIn("alice", "pw-a")
	id := e.start(alice)
	bob.signIn("bob", "pw-b")
	bob.open(e.start(bob)) // bob has his own sessions-host cookie

	if w := bob.do("GET", mainOrigin+"/open/"+id, nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("bob /open/<alice's>: %d, want 404", w.Code)
	}
	if w := bob.do("GET", sessOrigin+"/s/"+id+"/", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("bob /s/<alice's>/: %d, want 404", w.Code)
	}
	if w := bob.do("GET", mainOrigin+"/", nil, nil); strings.Contains(w.Body.String(), id) {
		t.Error("bob's home lists alice's session")
	}
	if w := bob.do("POST", mainOrigin+"/quit", url.Values{"id": {id}}, nil); w.Code != http.StatusNotFound {
		t.Errorf("bob quit alice's session: %d", w.Code)
	}
	if w := alice.open(id); w.Code != 200 {
		t.Errorf("alice's session gone after bob's attempts: %d", w.Code)
	}
}

// Ownership follows the OS's canonical name: alice signed in as ALICE and as alice@corp
// is one account with one session list (atelier-3b90b60-N3).
func TestSpellingsShareOneAccount(t *testing.T) {
	e := newEnv(t)
	a1, a2, a3 := e.browser(), e.browser(), e.browser()
	a1.signIn("alice", "pw-a")
	id := e.start(a1)
	a2.signIn("ALICE", "pw-a")
	a3.signIn("alice@corp", "pw-a")
	for _, b := range []*browser{a2, a3} {
		if w := b.do("GET", mainOrigin+"/", nil, nil); !strings.Contains(w.Body.String(), "/open/"+id) || !strings.Contains(w.Body.String(), `<span class="who">alice</span>`) {
			t.Errorf("home: %s", w.Body)
		}
		if w := b.open(id); w.Code != 200 {
			t.Errorf("open: %d", w.Code)
		}
	}
}

func TestUnknownHostRedirectsOrRefusesBeforeRouting(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	creates := e.be.creates
	for _, host := range []string{"evil.test", "atelier.test", "127.0.0.1:8443", "atelier.test:8443.evil.test", ""} {
		for _, path := range []string{"/", "/signin?next=%2Fadmin", "/s/" + id + "/", "/open/" + id, "//evil.test/x"} {
			for _, method := range []string{"GET", "HEAD"} {
				r := httptest.NewRequest(method, "/x", nil)
				r.Host = host
				r.URL, _ = url.ParseRequestURI(path)
				w := httptest.NewRecorder()
				e.front.ServeHTTP(w, r)
				if host == "" {
					if w.Code != http.StatusMisdirectedRequest {
						t.Errorf("no Host, %s %s: %d, want 421", method, path, w.Code)
					}
					continue
				}
				// A browser's GET goes to the main host, same path; nothing is served
				// under the other name (no page, no cookie, no proxying).
				if loc := w.Header().Get("Location"); w.Code != http.StatusFound || loc != "https://atelier.test:8443"+path {
					t.Errorf("Host %q, %s %s: %d to %q, want 302 to the main host", host, method, path, w.Code, loc)
				}
				if len(w.Header().Values("Set-Cookie")) > 0 {
					t.Errorf("Host %q, %s %s: sets a cookie", host, method, path)
				}
			}
		}
		for _, method := range []string{"POST", "PUT", "DELETE"} {
			r := httptest.NewRequest(method, "/signin", nil)
			r.Host = host
			w := httptest.NewRecorder()
			e.front.ServeHTTP(w, r)
			if w.Code != http.StatusMisdirectedRequest || !strings.Contains(w.Body.String(), "https://atelier.test:8443/") {
				t.Errorf("Host %q, %s: %d %q, want 421 naming the main host", host, method, w.Code, w.Body.String())
			}
		}
		r := httptest.NewRequest("POST", "/start", strings.NewReader("ide=fake"))
		r.Host = host
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		e.front.ServeHTTP(httptest.NewRecorder(), r)
	}
	if e.be.creates != creates {
		t.Error("a request for an unknown host started a session")
	}
	if w := b.do("GET", "https://ATELIER.test:8443/signin", nil, nil); w.Code != 200 {
		t.Errorf("upper-case Host: %d", w.Code) // hostnames are case-insensitive
	}
}

// Main-host writes refuse requests from anywhere but the main host's own pages, the
// sessions host included (it is same-site) (ADR-0016 amendment).
func TestMainHostRefusesCrossOriginWrites(t *testing.T) {
	for name, tc := range map[string]struct {
		headers map[string]string
		allow   bool
	}{
		"same-origin":                             {map[string]string{"Sec-Fetch-Site": "same-origin"}, true},
		"Origin is the main host":                 {map[string]string{"Sec-Fetch-Site": "", "Origin": mainOrigin}, true},
		"from the sessions host":                  {map[string]string{"Sec-Fetch-Site": "same-site", "Origin": sessOrigin}, false},
		"sessions-host Origin, no fetch metadata": {map[string]string{"Sec-Fetch-Site": "", "Origin": sessOrigin}, false},
		"cross-site":                              {map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.test"}, false},
		"typed URL":                               {map[string]string{"Sec-Fetch-Site": "none"}, false},
		"main host over http":                     {map[string]string{"Sec-Fetch-Site": "", "Origin": "http://" + mainHost}, false},
		"null Origin":                             {map[string]string{"Sec-Fetch-Site": "", "Origin": "null"}, false},
		"no headers":                              {map[string]string{"Sec-Fetch-Site": ""}, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			b := e.browser()
			b.signIn("alice", "pw-a")
			w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}}, tc.headers)
			if started := e.be.creates == 1; started != tc.allow {
				t.Errorf("started = %v, want %v (status %d)", started, tc.allow, w.Code)
			}
			if !tc.allow && w.Code != http.StatusForbidden {
				t.Errorf("status %d, want 403", w.Code)
			}
			// Sign-in and sign-out obey the same rule (no login CSRF).
			c := e.pam.calls
			b2 := e.browser()
			w = b2.do("POST", mainOrigin+"/signin", url.Values{"user": {"bob"}, "password": {"pw-b"}}, tc.headers)
			if got := b2.jar[mainHost][MainCookie] != ""; got != tc.allow || (!tc.allow && e.pam.calls != c) {
				t.Errorf("sign-in: signed in = %v, PAM calls %d -> %d; want %v", got, c, e.pam.calls, tc.allow)
			}
		})
	}
}

func TestTicketsAndCookiesDontCross(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	w := b.do("GET", mainOrigin+"/open/"+id, nil, nil)
	ticketURL := w.Header().Get("Location")
	if w := b.do("GET", ticketURL, nil, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("first use: %d", w.Code)
	}
	other := e.browser()
	if w := other.do("GET", ticketURL, nil, nil); w.Code != http.StatusForbidden || other.jar[sessionsHost][SessionsCookie] != "" {
		t.Errorf("second use: %d, cookie %q", w.Code, other.jar[sessionsHost][SessionsCookie])
	}
	// The main cookie's value is no good on the sessions host, and vice versa.
	mainTok, sessTok := b.jar[mainHost][MainCookie], b.jar[sessionsHost][SessionsCookie]
	x := e.browser()
	x.jar[sessionsHost] = map[string]string{SessionsCookie: mainTok, MainCookie: mainTok}
	if w := x.do("GET", sessOrigin+"/s/"+id+"/", nil, nil); w.Code != http.StatusSeeOther {
		t.Errorf("main token on the sessions host: %d, want a redirect to sign in", w.Code)
	}
	x.jar[mainHost] = map[string]string{MainCookie: sessTok}
	if w := x.do("GET", mainOrigin+"/", nil, nil); w.Code != http.StatusSeeOther {
		t.Errorf("sessions token on the main host: %d, want a redirect to sign in", w.Code)
	}
}

// A bookmark of a session URL, with nobody signed in: sessions host -> main host
// /open/<id> -> sign-in -> back to /open/<id> -> the session.
func TestBookmarkGoesRoundSignIn(t *testing.T) {
	e := newEnv(t)
	first := e.browser()
	first.signIn("alice", "pw-a")
	id := e.start(first)

	b := e.browser()
	w := b.do("GET", sessOrigin+"/s/"+id+"/", nil, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != mainOrigin+"/open/"+id {
		t.Fatalf("sessions host: %d %q", w.Code, w.Header().Get("Location"))
	}
	w = b.do("GET", mainOrigin+"/open/"+id, nil, nil)
	if want := "/signin?next=%2Fopen%2F" + id; w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
		t.Fatalf("main host: %d %q, want %q", w.Code, w.Header().Get("Location"), want)
	}
	w = b.do("POST", mainOrigin+"/signin", url.Values{"user": {"alice"}, "password": {"pw-a"}, "next": {"/open/" + id}}, nil)
	if w.Header().Get("Location") != "/open/"+id {
		t.Fatalf("after sign-in: %q", w.Header().Get("Location"))
	}
	if w := b.open(id); w.Code != 200 {
		t.Fatalf("open: %d", w.Code)
	}
	// Only a page load is redirected; a script's fetch gets the plain 404.
	if w := e.browser().do("GET", sessOrigin+"/s/"+id+"/api", nil, map[string]string{"Sec-Fetch-Mode": "cors"}); w.Code != http.StatusNotFound {
		t.Errorf("fetch without a cookie: %d", w.Code)
	}
}

func TestNextIsOnlyAnOpenPath(t *testing.T) {
	e := newEnv(t)
	for _, next := range []string{"//evil.test/", "https://evil.test/", "/open/../signout", "/open/x", "javascript:alert(1)", "/\\evil.test", "/s/abc/", "/open/x?to=a", "/open/%61bc", "//evil.test/open/abc"} {
		b := e.browser()
		w := b.do("POST", mainOrigin+"/signin", url.Values{"user": {"alice"}, "password": {"pw-a"}, "next": {next}}, nil)
		if w.Header().Get("Location") != "/" {
			t.Errorf("next %q: redirected to %q", next, w.Header().Get("Location"))
		}
	}
}

func TestSignOutEndsBothHosts(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	b.open(id)
	sess := b.jar[sessionsHost][SessionsCookie]
	b.do("POST", mainOrigin+"/signout", nil, nil)
	if b.jar[mainHost][MainCookie] != "" {
		t.Error("main cookie not cleared")
	}
	if w := b.do("GET", mainOrigin+"/", nil, nil); w.Code != http.StatusSeeOther {
		t.Errorf("home after sign-out: %d", w.Code)
	}
	b.jar[sessionsHost][SessionsCookie] = sess // the sessions host's cookie is still in the browser
	if w := b.do("GET", sessOrigin+"/s/"+id+"/", nil, nil); w.Code != http.StatusSeeOther {
		t.Errorf("session after sign-out: %d, want a redirect to sign in", w.Code)
	}
}

func TestFailedSignIns(t *testing.T) {
	for _, tc := range []struct {
		user, password string
		status         int
		says           string
	}{
		{"alice", "wrong-zz9", 401, "Wrong user name or password."},
		{"nobody", "pw-a", 401, "Wrong user name or password."},
		{"disabled", "pw-d", 401, "Wrong user name or password."}, // same words: no hint the password was right
		{"refused", "pw-n", 401, "Wrong user name or password."},  // no hint the account exists (d57d7bd-N1)
		{"renamed", "pw-r", 401, "Wrong user name or password."},  // PAM's user is another account
		{"nss-down", "x-zz9", 503, "Sign-in is unavailable"},
		{"down", "pw-down-zz9", 503, "Sign-in is unavailable"},
		{"alice", "", 401, "Enter your user name and password."},
	} {
		e := newEnv(t)
		b := e.browser()
		w := b.signIn(tc.user, tc.password)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.says) || b.jar[mainHost][MainCookie] != "" {
			t.Errorf("%s/%s: %d %q, cookie %q", tc.user, tc.password, w.Code, w.Body, b.jar[mainHost][MainCookie])
		}
		// Every failure is held to the minimum duration.
		if len(e.slept) != 1 || e.slept[0] <= 0 || e.slept[0] > DefaultMinFailure {
			t.Errorf("%s: slept %v, want one pause up to %v", tc.user, e.slept, DefaultMinFailure)
		}
		if strings.Contains(w.Body.String(), tc.password) && tc.password != "" {
			t.Errorf("%s: the page shows the password", tc.user)
		}
	}
}

func TestRateLimits(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	for range nameTries {
		b.signIn("alice", "wrong")
	}
	calls := e.pam.calls
	if w := b.signIn("alice", "pw-a"); w.Code != http.StatusTooManyRequests || e.pam.calls != calls {
		t.Fatalf("after %d failures: %d, PAM calls %d -> %d; want 429 without PAM", nameTries, w.Code, calls, e.pam.calls)
	}
	// Spelled differently, the same name is the same key.
	if w := b.signIn("ALICE", "pw-a"); w.Code != http.StatusTooManyRequests {
		t.Errorf("ALICE: %d", w.Code)
	}
	// Bob isn't affected.
	if w := b.signIn("bob", "pw-b"); w.Code != http.StatusSeeOther {
		t.Errorf("bob: %d", w.Code)
	}

	// The directory being down doesn't count against anyone.
	e = newEnv(t)
	b = e.browser()
	for range 3 * nameTries {
		if w := b.signIn("down", "x"); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("down: %d", w.Code)
		}
	}

	// Per address: many names from one place.
	e = newEnv(t)
	b = e.browser()
	for i := range addrTries {
		b.signIn("guess"+strconv.Itoa(i), "x")
	}
	calls = e.pam.calls
	if w := b.signIn("bob", "pw-b"); w.Code != http.StatusTooManyRequests || e.pam.calls != calls {
		t.Errorf("from a busy address: %d", w.Code)
	}
	// A name refused for its address keeps its own attempts (refunded): bob, refused
	// once above, still has all of his from another address.
	other := e.browser()
	other.addr = "198.51.100.7:1234"
	for range nameTries - 1 {
		other.signIn("bob", "wrong")
	}
	if w := other.signIn("bob", "pw-b"); w.Code != http.StatusSeeOther {
		t.Errorf("bob's attempts were used up by the address refusal: %d", w.Code)
	}
}

// Every spelling of one account shares one set of tries (atelier-d57d7bd-F1): the
// reviewer's probe, ten wrong passwords for each spelling from one address.
func TestSpellingsShareOneLimit(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	for _, spelling := range []string{"alice", "ALICE", "alice@corp", "alice@corp.example.com", `CORP\alice`, "alice@CORP.EXAMPLE.COM"} {
		for range 10 {
			b.signIn(spelling, "wrong")
		}
	}
	if e.pam.calls > nameTries {
		t.Fatalf("%d wrong passwords reached PAM for one account, want at most %d", e.pam.calls, nameTries)
	}
}

// A name without a usable account never reaches PAM, and NSS failing isn't counted.
func TestNoAccountNeverReachesPAM(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	for _, u := range []string{"nobody", "refused", "nss-down"} {
		b.signIn(u, "pw-a")
	}
	if e.pam.calls != 0 {
		t.Errorf("PAM called %d times", e.pam.calls)
	}
	for range 3 * addrTries {
		b.signIn("nss-down", "x")
	}
	if w := b.signIn("alice", "pw-a"); w.Code != http.StatusSeeOther {
		t.Errorf("NSS failures used up the address's tries: %d", w.Code)
	}
}

func TestPagesHaveSecurityHeaders(t *testing.T) {
	e := newEnv(t)
	w := e.browser().do("GET", mainOrigin+"/signin", nil, nil)
	h := w.Header()
	if !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("headers %v", h)
	} // A form's redirects may end on the sessions host (Start, Resume), and nowhere
	// else (atelier-25702dd-F1); the IDE tab gets no handle on the dashboard (-F2).
	if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' "+sessOrigin+";") {
		t.Errorf("form-action: %s", csp)
	}
	if h.Get("Cross-Origin-Opener-Policy") != "same-origin" {
		t.Errorf("COOP %q", h.Get("Cross-Origin-Opener-Policy"))
	}
}

func TestSessionsHostServesNothingElse(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/", "/signin", "/open/x", "/_atelier/other"} {
		if w := e.browser().do("GET", sessOrigin+path, nil, nil); w.Code != http.StatusNotFound {
			t.Errorf("sessions host %s: %d", path, w.Code)
		}
	}
	if w := e.browser().do("POST", sessOrigin+"/signin", url.Values{"user": {"alice"}, "password": {"pw-a"}}, nil); w.Code != http.StatusNotFound || e.pam.calls != 0 {
		t.Errorf("sign-in on the sessions host: %d", w.Code)
	}
}

// A deep link into a session, opened with nobody signed in, goes round /open and
// sign-in and lands where it pointed: a Quarto preview at /s/<id>/proxy/3689/.
func TestDeepLinkGoesRoundSignIn(t *testing.T) {
	e := newEnv(t)
	first := e.browser()
	first.signIn("alice", "pw-a")
	id := e.start(first)

	b := e.browser()
	w := b.do("GET", sessOrigin+"/s/"+id+"/proxy/3689/?x=1", nil, nil)
	open := "/open/" + id + "?to=" + url.QueryEscape("proxy/3689/?x=1")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != mainOrigin+open {
		t.Fatalf("sessions host: %d %q, want %q", w.Code, w.Header().Get("Location"), mainOrigin+open)
	}
	w = b.do("GET", mainOrigin+open, nil, nil)
	if want := "/signin?next=" + url.QueryEscape(open); w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
		t.Fatalf("main host: %d %q, want %q", w.Code, w.Header().Get("Location"), want)
	}
	w = b.do("POST", mainOrigin+"/signin", url.Values{"user": {"alice"}, "password": {"pw-a"}, "next": {open}}, nil)
	if w.Header().Get("Location") != open {
		t.Fatalf("after sign-in: %q, want %q", w.Header().Get("Location"), open)
	}
	if got := b.enter(open); got != "/s/"+id+"/proxy/3689/?x=1" {
		t.Fatalf("landed on %q", got)
	}
}

// enter follows main-host path open through the ticket and returns where the
// sessions host sends the browser, or "" if it doesn't get that far.
func (b *browser) enter(open string) string {
	b.e.t.Helper()
	w := b.do("GET", mainOrigin+open, nil, nil)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), sessOrigin+enterPath+"?ticket=") {
		return ""
	}
	w = b.do("GET", w.Header().Get("Location"), nil, nil)
	if w.Code != http.StatusSeeOther {
		return ""
	}
	return w.Header().Get("Location")
}

// Deny cases: a "to" that could leave the session (another session, another host,
// Atelier's own pages, a script) lands on the session's front page; another user's
// session is still a 404; sign-in keeps only a checked "to".
func TestDeepLinkStaysInTheSession(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	other := e.start(b)
	bad := []string{
		"../" + other + "/", "%2e%2e/" + other + "/", "a/../../" + other + "/", "a/%2E%2E/%2e%2e/x", "a%2f..%2f..%2fx",
		"./x", "/s/" + other + "/", "//evil.test/", "https://evil.test/", "javascript:alert(1)",
		"\\evil.test", "a\\..\\b", "a b", "a\nb", "a\x00b", strings.Repeat("a", maxTo+1),
	}
	for _, to := range bad {
		if got := b.enter("/open/" + id + "?to=" + url.QueryEscape(to)); got != "/s/"+id+"/" {
			t.Errorf("to %q: landed on %q, want the session's front page", to, got)
		}
		if got := safeNext("/open/" + id + "?to=" + url.QueryEscape(to)); got != "/open/"+id {
			t.Errorf("next with to %q: kept as %q", to, got)
		}
	}
	for _, to := range []string{"proxy/3689/", "?folder=/home/alice", "a/b%20c/?q=1#frag"} {
		want := "/s/" + id + "/" + strings.TrimSuffix(to, "#frag")
		if got := b.enter("/open/" + id + "?to=" + url.QueryEscape(to)); got != want {
			t.Errorf("to %q: landed on %q, want %q", to, got, want)
		}
	}
	// Someone else's session, with or without a deep link: not found.
	bob := e.browser()
	bob.signIn("bob", "pw-b")
	if w := bob.do("GET", mainOrigin+"/open/"+id+"?to=proxy%2F3689%2F", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("bob /open/<alice's>?to=: %d, want 404", w.Code)
	}
	// The sessions host never forwards a bad rest: the link goes to /open with none.
	for _, p := range []string{"/s/" + id + "/a%2f..%2f..%2fx", "/s/" + id + "/a%5cb"} {
		w := e.browser().do("GET", sessOrigin+p, nil, nil)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != mainOrigin+"/open/"+id {
			t.Errorf("sessions host %q: %d %q", p, w.Code, w.Header().Get("Location"))
		}
	}
}
