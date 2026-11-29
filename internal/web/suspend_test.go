package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Suspend from the home page; the home page, /open/<id> and the session's own URL
// then offer Resume (a GET changes nothing); Resume opens the IDE again.
func TestSuspendAndResumeFromTheWeb(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	b.open(id) // signed in on the sessions host too
	if w := b.do("GET", mainOrigin+"/", nil, nil); !strings.Contains(w.Body.String(), `href="/suspend?id=`+id+`"`) {
		t.Fatalf("home has no Suspend: %s", w.Body)
	}
	if w := b.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("suspend: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	home := b.do("GET", mainOrigin+"/", nil, nil).Body.String()
	if !strings.Contains(home, "Suspended") || !strings.Contains(home, `action="/resume"`) || strings.Contains(home, `href="/open/`+id) {
		t.Errorf("home after suspend: %s", home)
	}
	w := b.do("GET", mainOrigin+"/open/"+id, nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `action="/resume"`) || !strings.Contains(w.Body.String(), `value="`+id+`"`) {
		t.Errorf("/open of a suspended session: %d %s", w.Code, w.Body)
	}
	if w := b.do("GET", sessOrigin+"/s/"+id+"/", nil, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != mainOrigin+"/open/"+id {
		t.Errorf("the session's URL while suspended: %d %q", w.Code, w.Header().Get("Location"))
	}
	nav := map[string]string{"Sec-Fetch-Mode": "navigate"}
	if w := b.do("GET", sessOrigin+"/s/"+id+"/", nil, nav); w.Code != http.StatusSeeOther {
		t.Errorf("a navigation while suspended: %d", w.Code)
	}
	// An IDE asset isn't a page load: it gets the proxy's 404, not a redirect
	// (atelier-b769894-N1).
	if w := b.do("GET", sessOrigin+"/s/"+id+"/app.js", nil, map[string]string{"Sec-Fetch-Mode": "no-cors"}); w.Code != http.StatusNotFound {
		t.Errorf("an asset while suspended: %d %q", w.Code, w.Header().Get("Location"))
	}
	if got := e.l.List("alice"); len(got) != 1 || got[0].State != "suspended" {
		t.Fatalf("a GET resumed it: %+v", got)
	}
	w = b.do("POST", mainOrigin+"/resume", url.Values{"id": {id}}, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/open/"+id {
		t.Fatalf("resume: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	if w := b.open(id); w.Code != 200 || w.Body.String() != "IDE page" {
		t.Errorf("open after resume: %d %s", w.Code, w.Body)
	}
}

// The deny cases: bob can't suspend or resume alice's session, see that it is
// suspended, or be sent to its resume page.
func TestAnotherUserCantSuspendOrResume(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.browser(), e.browser()
	alice.signIn("alice", "pw-a")
	id := e.start(alice)
	bob.signIn("bob", "pw-b")
	bob.open(e.start(bob))
	if w := bob.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil); w.Code != http.StatusNotFound {
		t.Errorf("bob suspends alice's session: %d", w.Code)
	}
	if got := e.l.List("alice"); got[0].State != "running" {
		t.Fatalf("alice's session is %s", got[0].State)
	}
	alice.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil)
	if w := bob.do("POST", mainOrigin+"/resume", url.Values{"id": {id}}, nil); w.Code != http.StatusNotFound {
		t.Errorf("bob resumes alice's session: %d", w.Code)
	}
	if w := bob.do("GET", mainOrigin+"/open/"+id, nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("bob /open/<alice's suspended>: %d", w.Code)
	}
	for _, mode := range []string{"", "navigate"} {
		if w := bob.do("GET", sessOrigin+"/s/"+id+"/", nil, map[string]string{"Sec-Fetch-Mode": mode}); w.Code != http.StatusNotFound {
			t.Errorf("bob /s/<alice's suspended>/ (mode %q): %d %q", mode, w.Code, w.Header().Get("Location"))
		}
	}
	if got := e.l.List("alice"); got[0].State != "suspended" {
		t.Errorf("alice's session is %s", got[0].State)
	}
	// And a cross-site form can't suspend it for her.
	alice.do("POST", mainOrigin+"/resume", url.Values{"id": {id}}, nil)
	if w := alice.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, map[string]string{"Sec-Fetch-Site": "cross-site"}); w.Code != http.StatusForbidden {
		t.Errorf("cross-site suspend: %d", w.Code)
	}
	if got := e.l.List("alice"); got[0].State != "running" {
		t.Errorf("alice's session is %s after a cross-site suspend", got[0].State)
	}
}

// A save step that fails leaves the session running, and says so in words.
func TestSuspendThatCantSaveSaysSo(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	e.be.execCode = 1
	w := b.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "left running") {
		t.Errorf("suspend that can't save: %d %s", w.Code, w.Body)
	}
	if got := e.l.List("alice"); got[0].State != "running" {
		t.Errorf("session is %s", got[0].State)
	}
	// Resuming a running session isn't possible; it's an error page, not a crash.
	if w := b.do("POST", mainOrigin+"/resume", url.Values{"id": {id}}, nil); w.Code != http.StatusInternalServerError {
		t.Errorf("resume while running: %d", w.Code)
	}
}

// A deep link to a suspended session survives the resume: the suspended page carries
// it, and Resume lands where it pointed.
func TestResumeKeepsTheDeepLink(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	b.open(id)
	b.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil)

	to := "proxy/3689/?x=1"
	open := "/open/" + id + "?to=" + url.QueryEscape(to)
	if w := b.do("GET", sessOrigin+"/s/"+id+"/"+to, nil, nil); w.Header().Get("Location") != mainOrigin+open {
		t.Fatalf("suspended deep link: %d %q, want %q", w.Code, w.Header().Get("Location"), mainOrigin+open)
	}
	w := b.do("GET", mainOrigin+open, nil, nil)
	if field := `name="to" value="proxy/3689/?x=1"`; w.Code != 200 || !strings.Contains(w.Body.String(), field) {
		t.Fatalf("suspended page has no %s: %d %s", field, w.Code, w.Body)
	}
	w = b.do("POST", mainOrigin+"/resume", url.Values{"id": {id}, "to": {to}}, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != open {
		t.Fatalf("resume: %d %q, want %q", w.Code, w.Header().Get("Location"), open)
	}
	if got := b.enter(open); got != "/s/"+id+"/"+to {
		t.Errorf("landed on %q", got)
	}
}

// Deny cases: a "to" that could leave the session is neither put on the suspended
// page nor kept by Resume, which lands on the session's front page; bob still can't
// resume alice's session with one.
func TestResumeDeepLinkStaysInTheSession(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	id := e.start(b)
	other := e.start(b)
	bob := e.browser()
	bob.signIn("bob", "pw-b")
	for _, to := range []string{"../" + other + "/", "%2e%2e/" + other + "/", "/s/" + other + "/", "//evil.test/", "https://evil.test/", "javascript:alert(1)", "a\\b", "a\nb"} {
		b.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil)
		if w := b.do("GET", mainOrigin+"/open/"+id+"?to="+url.QueryEscape(to), nil, nil); strings.Contains(w.Body.String(), `name="to"`) {
			t.Errorf("to %q: on the suspended page: %s", to, w.Body)
		}
		if w := bob.do("POST", mainOrigin+"/resume", url.Values{"id": {id}, "to": {to}}, nil); w.Code != http.StatusNotFound {
			t.Errorf("to %q: bob resumes alice's session: %d", to, w.Code)
		}
		w := b.do("POST", mainOrigin+"/resume", url.Values{"id": {id}, "to": {to}}, nil)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/open/"+id {
			t.Errorf("to %q: resume went to %q, want /open/%s", to, w.Header().Get("Location"), id)
		}
	}
}
