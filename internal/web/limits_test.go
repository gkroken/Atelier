package web

import (
	"errors"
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

var (
	smallP = launcher.Profile{Name: "small", Title: "Small", CPUs: 2, Memory: 8 << 30}
	largeP = launcher.Profile{Name: "large", Title: "Large", CPUs: 8, Memory: 64 << 30}
)

// The New Session page offers the granted sizes, smallest first and chosen; one size is
// shown as text; "Need more?" only when sizes exist the user lacks.
func TestNewSessionOffersTheGrantedSizes(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	e.policy.grants["alice"] = launcher.Grant{Limited: true, Profiles: []launcher.Profile{smallP, largeP}, Cap: 4, More: true}
	page := b.do("GET", mainOrigin+"/new", nil, nil).Body.String()
	if !strings.Contains(page, `name="profile" value="small" checked`) || !strings.Contains(page, `name="profile" value="large">`) ||
		strings.Index(page, `value="small"`) > strings.Index(page, `value="large"`) || !strings.Contains(page, "8 CPUs · 64 GB") ||
		!strings.Contains(page, "Need more?") || strings.Contains(page, " disabled>") {
		t.Errorf("two sizes: %s", page)
	}
	e.policy.grants["alice"] = launcher.Grant{Limited: true, Profiles: []launcher.Profile{smallP}, Cap: 4}
	page = b.do("GET", mainOrigin+"/new", nil, nil).Body.String()
	if !strings.Contains(page, `type="hidden" name="profile" value="small"`) || !strings.Contains(page, `<span class="t">Small</span><span class="d">2 CPUs · 8 GB</span>`) ||
		strings.Contains(page, `type="radio" name="profile"`) || strings.Contains(page, "Need more?") {
		t.Errorf("one size: %s", page)
	}
	// The size chosen is the size started.
	e.policy.grants["alice"] = launcher.Grant{Limited: true, Profiles: []launcher.Profile{smallP, largeP}, Cap: 4}
	b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "profile": {"large"}}, nil)
	if got := e.l.List("alice"); len(got) != 1 || got[0].Profile != "large" {
		t.Errorf("started %+v", got)
	}
}

// The counter, and at the cap the notice and a disabled Start; nothing granted, or the
// grant not loadable, says so and disables Start too.
func TestCapAndEmptyGrantOnThePages(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	e.policy.grants["alice"] = launcher.Grant{Cap: 2}
	e.start(b)
	home := b.do("GET", mainOrigin+"/", nil, nil).Body.String()
	if !strings.Contains(home, "1 of 2 running") || strings.Contains(home, "at your limit") {
		t.Errorf("below the cap: %s", home)
	}
	e.start(b)
	home = b.do("GET", mainOrigin+"/", nil, nil).Body.String()
	newp := b.do("GET", mainOrigin+"/new", nil, nil).Body.String()
	for name, page := range map[string]string{"home": home, "new": newp} {
		if !strings.Contains(page, "2 of 2 running") || !strings.Contains(page, "at your limit of 2 running sessions") {
			t.Errorf("%s at the cap: %s", name, page)
		}
	}
	if !strings.Contains(newp, `<button class="primary" disabled>Start session`) {
		t.Errorf("Start not disabled at the cap")
	}
	for name, setup := range map[string]func(){
		"nothing granted": func() { e.policy.grants["alice"] = launcher.Grant{Limited: true, Cap: 9} },
		"grant fails":     func() { e.policy.err = errors.New("NSS down") },
	} {
		setup()
		page := b.do("GET", mainOrigin+"/new", nil, nil).Body.String()
		if !strings.Contains(page, `<button class="primary" disabled>Start session`) ||
			!(strings.Contains(page, "No session size is available") || strings.Contains(page, "load your options")) {
			t.Errorf("%s: %s", name, page)
		}
	}
}

func TestSizeText(t *testing.T) {
	for want, p := range map[string]launcher.Profile{
		"1 CPU · 512 MB": {CPUs: 1, Memory: 512 << 20}, "4 CPUs · 16 GB": {CPUs: 4, Memory: 16 << 30},
		"2 CPUs · 1536 MB": {CPUs: 2, Memory: 1536 << 20},
	} {
		if got := sizeText(p); got != want {
			t.Errorf("sizeText(%+v) = %q, want %q", p, got, want)
		}
	}
}
