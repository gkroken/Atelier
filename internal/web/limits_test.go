package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gkroken/Atelier/internal/launcher"
)

// At the cap, a start and a resume are refused in words that say what to do; a profile
// that isn't granted is refused. Nothing is started.
func TestLimitsInTheWeb(t *testing.T) {
	e := newEnv(t)
	e.policy.grants["alice"] = launcher.Grant{Limited: true, Profiles: []launcher.Profile{{Name: "small", Title: "Small", CPUs: 2, Memory: 8 << 30}}, Cap: 1}
	b := e.browser()
	b.signIn("alice", "pw-a")
	w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "profile": {"large"}}, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "available to you") {
		t.Errorf("start with a profile not granted: %d %s", w.Code, w.Body)
	}
	id := e.start(b)
	w = b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}}, nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "limit of 1 running sessions") {
		t.Errorf("start at the cap: %d %s", w.Code, w.Body)
	}
	b.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil)
	e.start(b) // the suspended one doesn't count
	w = b.do("POST", mainOrigin+"/resume", url.Values{"id": {id}}, nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Suspend or quit one") {
		t.Errorf("resume at the cap: %d %s", w.Code, w.Body)
	}
	if n := len(e.l.List("alice")); n != 2 {
		t.Errorf("listed %d", n)
	}
}
