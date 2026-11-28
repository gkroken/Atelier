package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A name given on New Session shows on the row, with the IDE beside it; Rename changes
// it and an empty name goes back to the IDE's title; a bad name is refused with a
// reason; a suspended row says who suspended it.
func TestSessionNamesInTheWeb(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	if page := b.do("GET", mainOrigin+"/new", nil, nil).Body.String(); !strings.Contains(page, `name="name" maxlength="80"`) {
		t.Errorf("no name field: %s", page)
	}
	w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "name": {"Thesis <ch. 3>"}}, nil)
	id := strings.TrimPrefix(w.Header().Get("Location"), "/open/")
	home := b.do("GET", mainOrigin+"/", nil, nil).Body.String()
	if !strings.Contains(home, `<div class="name">Thesis &lt;ch. 3&gt;</div>`) || !strings.Contains(home, `href="/rename?id=`+id+`"`) {
		t.Errorf("named row: %s", home)
	}
	if page := b.do("GET", mainOrigin+"/rename?id="+id, nil, nil).Body.String(); !strings.Contains(page, `value="Thesis &lt;ch. 3&gt;"`) {
		t.Errorf("rename page: %s", page)
	}
	if w := b.do("POST", mainOrigin+"/rename", url.Values{"id": {id}, "name": {"Chapter 4"}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	if home := b.do("GET", mainOrigin+"/", nil, nil).Body.String(); !strings.Contains(home, `<div class="name">Chapter 4</div>`) {
		t.Errorf("renamed row: %s", home)
	}
	w = b.do("POST", mainOrigin+"/rename", url.Values{"id": {id}, "name": {"two\nlines"}}, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "That name can") {
		t.Errorf("bad name: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "name": {strings.Repeat("x", 81)}}, nil); w.Code != http.StatusBadRequest {
		t.Errorf("long name at start: %d", w.Code)
	}
	b.do("POST", mainOrigin+"/rename", url.Values{"id": {id}, "name": {""}}, nil)
	b.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil)
	home = b.do("GET", mainOrigin+"/", nil, nil).Body.String()
	if !strings.Contains(home, `<div class="name">Fake</div>`) || strings.Contains(home, "Chapter 4") {
		t.Errorf("cleared and suspended: %s", home)
	}
	if !strings.Contains(home, "just now by you") {
		t.Errorf("suspended row doesn't say who: %s", home)
	}
}

// Bob can't see or rename alice's session: 404 both ways, and her name is unchanged.
func TestRenameIsOwnerOnly(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.browser(), e.browser()
	alice.signIn("alice", "pw-a")
	bob.signIn("bob", "pw-b")
	w := alice.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "name": {"Mine"}}, nil)
	id := strings.TrimPrefix(w.Header().Get("Location"), "/open/")
	if w := bob.do("GET", mainOrigin+"/rename?id="+id, nil, nil); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "Mine") {
		t.Errorf("bob's rename page: %d", w.Code)
	}
	if w := bob.do("POST", mainOrigin+"/rename", url.Values{"id": {id}, "name": {"Bob's"}}, nil); w.Code != http.StatusNotFound {
		t.Errorf("bob's rename: %d", w.Code)
	}
	if s, _ := e.l.Get("alice", id); s.Name != "Mine" {
		t.Errorf("name now %q", s.Name)
	}
}
