package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/launcher"
)

// rowOf is the dashboard's row for session id, or "".
func rowOf(page, id string) string {
	_, li, ok := strings.Cut(page, `<li id="s-`+id+`"`)
	if !ok {
		return ""
	}
	_, li, _ = strings.Cut(li, ">")
	li, _, _ = strings.Cut(li, "</li>")
	return li
}

// has reports which of the actions a row offers.
func actions(row, id string) map[string]bool {
	return map[string]bool{
		"open":    strings.Contains(row, `href="/open/`+id+`"`),
		"suspend": strings.Contains(row, `href="/suspend?id=`+id+`"`),
		"quit":    strings.Contains(row, `href="/quit?id=`+id+`"`),
		"resume":  strings.Contains(row, `action="/resume"`),
	}
}

// Each state shows its state in words and exactly the actions the availability table
// allows (ui-spec §5, §5.2 acceptance 1).
func TestDashboardActionsPerState(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	run, sus, busy := e.start(b), e.start(b), e.start(b)
	b.do("POST", mainOrigin+"/suspend", url.Values{"id": {sus}}, nil)
	hold := make(chan struct{})
	e.be.mu.Lock()
	e.be.execHold = hold
	e.be.mu.Unlock()
	done := make(chan struct{})
	go func() { defer close(done); b.do("POST", mainOrigin+"/suspend", url.Values{"id": {busy}}, nil) }()
	for e.l.List("alice")[0].Doing == "" && e.l.List("alice")[1].Doing == "" && e.l.List("alice")[2].Doing == "" {
		time.Sleep(time.Millisecond)
	}
	page := b.do("GET", mainOrigin+"/", nil, nil).Body.String()
	for _, tc := range []struct {
		id, state string
		want      map[string]bool
	}{
		{run, "Running", map[string]bool{"open": true, "suspend": true, "quit": true, "resume": false}},
		{sus, "Suspended just now", map[string]bool{"open": false, "suspend": false, "quit": true, "resume": true}},
		{busy, "Suspending…", map[string]bool{"open": false, "suspend": false, "quit": false, "resume": false}},
	} {
		row := rowOf(page, tc.id)
		if !strings.Contains(row, tc.state) {
			t.Errorf("%s row doesn't say %q: %s", tc.state, tc.state, row)
		}
		if got := actions(row, tc.id); !mapsEqual(got, tc.want) {
			t.Errorf("%s row actions %v, want %v", tc.state, got, tc.want)
		}
	}
	if !strings.Contains(page, "Running · 2") || !strings.Contains(page, "Suspended · 1") || !strings.Contains(page, "2 running") {
		t.Errorf("sections and counter wrong")
	}
	// While it is busy, neither confirmation is offered.
	for _, path := range []string{"/suspend?id=", "/quit?id="} {
		if w := b.do("GET", mainOrigin+path+busy, nil, nil); w.Code != http.StatusSeeOther {
			t.Errorf("GET %s<busy>: %d", path, w.Code)
		}
	}
	close(hold)
	<-done
}

func mapsEqual(a, b map[string]bool) bool {
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return len(a) == len(b)
}

// The suspend confirmation shows what the IDE says is kept as it is, and nothing is
// added to it: VS Code's "unsaved new files come back" mustn't be followed by "save
// your open files first".
func TestConfirmShowsKeepsAsIs(t *testing.T) {
	for _, c := range []struct{ keeps, want, not string }{
		{"Your open editors come back.", "<li>Your open editors come back.</li>", "Save your"},
		{"", "Variables in memory and running kernels are not kept.", "come back"},
	} {
		var b strings.Builder
		err := confirmPage.Execute(&b, map[string]any{"Session": launcher.Session{ID: "x"}, "Action": "suspend",
			"Title": "Suspend Fake?", "IDE": "Fake", "Keeps": c.keeps})
		if err != nil || !strings.Contains(b.String(), c.want) || strings.Contains(b.String(), c.not) {
			t.Errorf("keeps %q: %v\n%s", c.keeps, err, b.String())
		}
	}
}

// The confirmations say what happens to the user's work, and a GET changes nothing.
func TestConfirmPages(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	w := b.do("GET", mainOrigin+"/suspend?id="+id, nil, nil)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "Suspend Fake?") || !strings.Contains(body, "Running code stops") ||
		!strings.Contains(body, `action="/suspend"`) || !strings.Contains(body, `value="`+id+`"`) {
		t.Errorf("suspend confirmation: %d %s", w.Code, body)
	}
	w = b.do("GET", mainOrigin+"/quit?id="+id, nil, nil)
	body = w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "Quit Fake?") || !strings.Contains(body, "can't be resumed") ||
		!strings.Contains(body, `href="/" autofocus`) || !strings.Contains(body, `action="/quit"`) {
		t.Errorf("quit confirmation: %d %s", w.Code, body)
	}
	if got := e.l.List("alice"); len(got) != 1 || got[0].State != "running" {
		t.Errorf("a GET changed the session: %+v", got)
	}
	// A suspended session can't be suspended again; it can be quit.
	b.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil)
	if w := b.do("GET", mainOrigin+"/suspend?id="+id, nil, nil); w.Code != http.StatusSeeOther {
		t.Errorf("suspend confirmation of a suspended session: %d", w.Code)
	}
	if w := b.do("GET", mainOrigin+"/quit?id="+id, nil, nil); w.Code != 200 {
		t.Errorf("quit confirmation of a suspended session: %d", w.Code)
	}
}

// The deny cases: bob gets no confirmation page for alice's session, and nothing that
// names it.
func TestAnotherUserGetsNoConfirmation(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.browser(), e.browser()
	alice.signIn("alice", "pw-a")
	id := e.start(alice)
	bob.signIn("bob", "pw-b")
	for _, path := range []string{"/suspend?id=", "/quit?id="} {
		if w := bob.do("GET", mainOrigin+path+id, nil, nil); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), id) {
			t.Errorf("bob GET %s<alice's>: %d", path, w.Code)
		}
	}
	if w := bob.do("GET", mainOrigin+"/suspend?id=not-an-id", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("bad id: %d", w.Code)
	}
}

// With no sessions the page says so and offers New session; the New Session page
// offers the IDEs and starts one.
func TestEmptyDashboardAndNewSession(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	page := b.do("GET", mainOrigin+"/", nil, nil).Body.String()
	if !strings.Contains(page, "No sessions yet") || !strings.Contains(page, "Start Fake.") || !strings.Contains(page, `href="/new"`) {
		t.Errorf("empty dashboard: %s", page)
	}
	w := b.do("GET", mainOrigin+"/new", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `name="ide" id="ide-0" value="fake" checked`) || !strings.Contains(w.Body.String(), `action="/start"`) {
		t.Errorf("new session page: %d %s", w.Code, w.Body)
	}
	if w := b.do("GET", mainOrigin+"/new", nil, nil); w.Header().Get("Content-Security-Policy") == "" {
		t.Error("new session page without CSP")
	}
	e.start(b)
	if page := b.do("GET", mainOrigin+"/", nil, nil).Body.String(); strings.Contains(page, "No sessions yet") {
		t.Error("empty state with a session")
	}
}

func TestListWords(t *testing.T) {
	for in, want := range map[string]string{"": "a session", "A": "A", "A,B": "A or B", "A,B,C": "A, B or C"} {
		var w []string
		if in != "" {
			w = strings.Split(in, ",")
		}
		if got := listWords(w); got != want {
			t.Errorf("listWords(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAgo(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		10 * time.Second: "just now", time.Minute: "1 minute ago", 5 * time.Minute: "5 minutes ago",
		time.Hour: "1 hour ago", 23 * time.Hour: "23 hours ago", 30 * time.Hour: "yesterday",
		50 * time.Hour: "2 days ago", 41 * 24 * time.Hour: "41 days ago",
	} {
		if got := ago(now, now.Add(-d)); got != want {
			t.Errorf("ago(%v) = %q, want %q", d, got, want)
		}
	}
	if ago(now, time.Time{}) != "" {
		t.Error("zero time")
	}
}

// The dashboard's script (ui-spec §1.7): served on the main host only, the same for
// everyone (no sign-in needed, nothing personal in it), allowed by the CSP as a
// same-origin script only (never inline); the dashboard loads it and carries the
// hooks it uses. Without it everything still works (the other tests post forms).
func TestDashboardScript(t *testing.T) {
	e := newEnv(t)
	anon := e.browser()
	w := anon.do("GET", mainOrigin+assetPath, nil, nil)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(w.Body.String(), "main[data-live]") {
		t.Fatalf("script: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("script headers: %v", w.Header())
	}
	if w := anon.do("GET", sessOrigin+assetPath, nil, nil); w.Code == http.StatusOK && strings.Contains(w.Body.String(), "main[data-live]") {
		t.Error("the sessions host serves the script")
	}
	if w := anon.do("POST", mainOrigin+assetPath, nil, nil); w.Code == http.StatusOK {
		t.Errorf("POST to the script: %d", w.Code)
	}
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	w = b.do("GET", mainOrigin+"/", nil, nil)
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self';") || !strings.Contains(csp, "connect-src 'self';") || strings.Contains(csp, "unsafe-eval") || strings.Count(csp, "unsafe-inline") != 1 || !strings.Contains(csp, "style-src 'unsafe-inline'") {
		t.Errorf("CSP: %s", csp)
	}
	page := w.Body.String()
	for _, want := range []string{
		`<main data-live>`, `<script src="/assets/atelier.js" defer></script>`, `id="live" class="sr" aria-live="polite"`,
		`<li id="s-` + id + `" data-name="Fake" data-state="running" data-say="Running">`, `href="/new" data-dialog`,
		`href="/suspend?id=` + id + `" data-dialog`, `href="/quit?id=` + id + `" data-dialog`, `href="/rename?id=` + id + `" data-dialog`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("dashboard lacks %s", want)
		}
	}
	if strings.Contains(page, "<script>") || strings.Contains(page, " onclick=") {
		t.Error("an inline script on the dashboard")
	}
	// The admin overview follows changes the same way (ui-spec §4.1).
	e.policy.admins = map[string]bool{"alice": true}
	admin := b.do("GET", mainOrigin+"/admin/sessions", nil, nil).Body.String()
	for _, want := range []string{`<main class="wide" data-live>`, `<script src="/assets/atelier.js" defer></script>`, `<tr id="a-` + id + `" data-name="Fake (alice)" data-state="running" data-say="Running `} {
		if !strings.Contains(admin, want) {
			t.Errorf("admin overview lacks %s", want)
		}
	}
}
