package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gkroken/Atelier/internal/ide"
)

// The folder field: the row shows "~/folder"; a path out of the home is a 400 with a
// reason; a folder the IDE can't open says so at start, and at resume leaves the
// session suspended with a message saying why.
func TestFolderInTheWeb(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	if page := b.do("GET", mainOrigin+"/new", nil, nil).Body.String(); !strings.Contains(page, `name="folder"`) {
		t.Errorf("no folder field: %s", page)
	}
	w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "folder": {"~/projects/thesis"}}, nil)
	id := strings.TrimPrefix(w.Header().Get("Location"), "/open/")
	if home := b.do("GET", mainOrigin+"/", nil, nil).Body.String(); !strings.Contains(home, `<span class="mono">~/projects/thesis</span>`) {
		t.Errorf("row: %s", home)
	}
	w = b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "folder": {"../bob"}}, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "folder inside your home folder") {
		t.Errorf("../bob: %d %s", w.Code, w.Body)
	}
	b.do("POST", mainOrigin+"/suspend", url.Values{"id": {id}}, nil)
	e.be.mu.Lock()
	e.be.exitCode = ide.ExitNoFolder
	e.be.mu.Unlock()
	w = b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "folder": {"gone"}}, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no such folder") {
		t.Errorf("missing at start: %d %s", w.Code, w.Body)
	}
	w = b.do("POST", mainOrigin+"/resume", url.Values{"id": {id}}, nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "left suspended") {
		t.Errorf("missing at resume: %d %s", w.Code, w.Body)
	}
}
