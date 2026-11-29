package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/launcher"
)

// adminEnv: alice is the admin; bob has a running session.
func adminEnv(t *testing.T) (e *env, admin, bob *browser, bobID string) {
	t.Helper()
	e = newEnv(t)
	e.policy.admins = map[string]bool{"alice": true}
	admin, bob = e.browser(), e.browser()
	admin.signIn("alice", "pw-a")
	bob.signIn("bob", "pw-b")
	return e, admin, bob, e.start(bob)
}

// The deny cases: someone who isn't an admin gets 403 for every admin page and action,
// existing or not, sees no Administration link, and changes nothing; a failing admin
// check is 503, never a page.
func TestAdminPagesDenied(t *testing.T) {
	e, _, bob, bobID := adminEnv(t)
	gets := []string{"/admin", "/admin/", "/admin/sessions", "/admin/images", "/admin/access", "/admin/access?user=alice", "/admin/suspend?id=" + bobID, "/admin/terminate?id=" + bobID, "/admin/nosuchpage"}
	posts := []string{"/admin/suspend", "/admin/terminate", "/admin/images/retry"}
	check := func(who string, want int) {
		t.Helper()
		for _, p := range gets {
			if w := bob.do("GET", mainOrigin+p, nil, nil); w.Code != want || strings.Contains(w.Body.String(), "<td>bob</td>") {
				t.Errorf("%s GET %s: %d, want %d", who, p, w.Code, want)
			}
		}
		for _, p := range posts {
			if w := bob.do("POST", mainOrigin+p, url.Values{"id": {bobID}}, nil); w.Code != want {
				t.Errorf("%s POST %s: %d, want %d", who, p, w.Code, want)
			}
		}
	}
	check("bob", http.StatusForbidden)
	if home := bob.do("GET", mainOrigin+"/", nil, nil).Body.String(); strings.Contains(home, "Administration") {
		t.Error("bob sees the Administration link")
	}
	e.policy.mu.Lock()
	e.policy.admins["bob"] = true
	e.policy.adminErr = errors.New("sssd down")
	e.policy.mu.Unlock()
	check("bob while the check fails", http.StatusServiceUnavailable)
	if s, ok := e.l.Get("bob", bobID); !ok || s.State != "running" {
		t.Errorf("bob's session after denied calls: %+v %v", s, ok)
	}
}

// An admin sees everyone's sessions with owner and summary, suspends one through the
// confirmation (the owner's row then says by an administrator), and terminates it. No
// admin page links into a session; the admin can't open bob's session either.
func TestAdminPages(t *testing.T) {
	e, admin, bob, bobID := adminEnv(t)
	aliceID := e.start(admin)
	if home := admin.do("GET", mainOrigin+"/", nil, nil).Body.String(); !strings.Contains(home, `href="/admin/sessions">Administration`) {
		t.Error("no Administration link for the admin")
	}
	page := admin.do("GET", mainOrigin+"/admin/sessions", nil, nil).Body.String()
	for _, want := range []string{`id="a-` + bobID, `id="a-` + aliceID, "<td>bob</td>", "2 running · 0 suspended", `href="/admin/suspend?id=` + bobID} {
		if !strings.Contains(page, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	confirm := admin.do("GET", mainOrigin+"/admin/suspend?id="+bobID, nil, nil).Body.String()
	if !strings.Contains(confirm, "(bob)?") {
		t.Errorf("confirm: %s", confirm)
	}
	for name, p := range map[string]string{"overview": page, "confirm": confirm} {
		if strings.Contains(p, "/open/") || strings.Contains(p, "/s/") {
			t.Errorf("%s links into a session", name)
		}
	}
	if w := admin.do("POST", mainOrigin+"/admin/suspend", url.Values{"id": {bobID}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("suspend: %d %s", w.Code, w.Body)
	}
	if home := bob.do("GET", mainOrigin+"/", nil, nil).Body.String(); !strings.Contains(home, "by an administrator") {
		t.Errorf("bob's row doesn't say who: %s", home)
	}
	if w := admin.do("GET", mainOrigin+"/open/"+bobID, nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("admin opened bob's session: %d", w.Code)
	}
	if w := admin.do("POST", mainOrigin+"/resume", url.Values{"id": {bobID}}, nil); w.Code != http.StatusNotFound {
		t.Errorf("admin resumed bob's session: %d", w.Code)
	}
	if w := admin.do("POST", mainOrigin+"/admin/terminate", url.Values{"id": {bobID}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("terminate: %d %s", w.Code, w.Body)
	}
	if _, ok := e.l.Get("bob", bobID); ok {
		t.Error("still listed after terminate")
	}
	if w := admin.do("POST", mainOrigin+"/admin/terminate", url.Values{"id": {bobID}}, nil); w.Code != http.StatusNotFound {
		t.Errorf("terminate again: %d", w.Code)
	}
}

// The Administration link shows on every signed-in page for an admin, not only the
// dashboard; never for anyone else.
func TestAdministrationLinkOnEveryPage(t *testing.T) {
	e, admin, bob, bobID := adminEnv(t)
	aliceID := e.start(admin)
	for _, p := range []string{"/", "/new", "/rename?id=" + aliceID, "/suspend?id=" + aliceID, "/quit?id=" + aliceID, "/admin/sessions", "/admin/images"} {
		if page := admin.do("GET", mainOrigin+p, nil, nil).Body.String(); !strings.Contains(page, `href="/admin/sessions"`) {
			t.Errorf("admin GET %s: no Administration link", p)
		}
	}
	for _, p := range []string{"/", "/new", "/rename?id=" + bobID, "/quit?id=" + bobID} {
		if page := bob.do("GET", mainOrigin+p, nil, nil).Body.String(); strings.Contains(page, "/admin/") {
			t.Errorf("bob GET %s shows an admin link", p)
		}
	}
}

func TestSpanAndGB(t *testing.T) {
	for in, want := range map[int64]string{512 << 20: "512 MB", 1 << 30: "1 GB", 412 << 30: "412 GB"} {
		if got := gb(in); got != want {
			t.Errorf("gb(%d) = %q, want %q", in, got, want)
		}
	}
}

// Terminate with a message: the confirmation asks for it, the owner's home page shows
// it (escaped) until they dismiss it, nobody else sees it, and only the owner's
// dismiss counts.
func TestTerminateMessageNotice(t *testing.T) {
	_, admin, bob, bobID := adminEnv(t)
	conf := admin.do("GET", mainOrigin+"/admin/terminate?id="+bobID, nil, nil).Body.String()
	if !strings.Contains(conf, `name="message" maxlength="500"`) || !strings.Contains(conf, "Message to bob") {
		t.Fatalf("the terminate confirmation has no message field: %s", conf[strings.Index(conf, "<main"):])
	}
	msg := `Host <b>maintenance</b> tonight, "save"`
	if w := admin.do("POST", mainOrigin+"/admin/terminate", url.Values{"id": {bobID}, "message": {msg}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("terminate: %d", w.Code)
	}
	home := bob.do("GET", mainOrigin+"/", nil, nil).Body.String()
	want := `An administrator ended <strong>Fake</strong> at `
	escaped := `: “Host &lt;b&gt;maintenance&lt;/b&gt; tonight, &#34;save&#34;”`
	if !strings.Contains(home, want) || !strings.Contains(home, escaped) || strings.Contains(home, "<b>maintenance") {
		t.Fatalf("bob's notice: %s", home[strings.Index(home, "<main"):])
	}
	if strings.Contains(admin.do("GET", mainOrigin+"/", nil, nil).Body.String(), "An administrator ended") {
		t.Error("alice sees bob's notice")
	}
	// Deny: alice (an admin, even) dismissing bob's notice changes nothing.
	if w := admin.do("POST", mainOrigin+"/dismiss", url.Values{"id": {bobID}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("alice's dismiss: %d", w.Code)
	}
	if !strings.Contains(bob.do("GET", mainOrigin+"/", nil, nil).Body.String(), `id="n-`+bobID+`"`) {
		t.Fatal("alice dismissed bob's notice")
	}
	if w := bob.do("POST", mainOrigin+"/dismiss", url.Values{"id": {bobID}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("dismiss: %d", w.Code)
	}
	if strings.Contains(bob.do("GET", mainOrigin+"/", nil, nil).Body.String(), "An administrator ended") {
		t.Error("the notice stayed after its owner dismissed it")
	}
}

// Session output: no link and no page while admin.showSessionOutput is off; when on,
// for admins only, as escaped plain text.
func TestAdminOutputPage(t *testing.T) {
	_, admin, bob, bobID := adminEnv(t)
	if det := admin.do("GET", mainOrigin+"/admin/sessions/"+bobID, nil, nil).Body.String(); strings.Contains(det, "output-link") {
		t.Error("output link with the setting off")
	}
	if w := admin.do("GET", mainOrigin+"/admin/sessions/"+bobID+"/output", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("output page with the setting off: %d", w.Code)
	}

	e := newEnv(t, func(o *launcher.Options) { o.ShowOutput = true })
	e.policy.admins = map[string]bool{"alice": true}
	admin, bob = e.browser(), e.browser()
	admin.signIn("alice", "pw-a")
	bob.signIn("bob", "pw-b")
	bobID = e.start(bob)
	det := admin.do("GET", mainOrigin+"/admin/sessions/"+bobID, nil, nil).Body.String()
	if !strings.Contains(det, `<dd id="output-link"><a href="/admin/sessions/`+bobID+`/output">Last 50 lines</a>`) {
		t.Errorf("no output link: %s", det[strings.Index(det, "Technical details"):])
	}
	w := admin.do("GET", mainOrigin+"/admin/sessions/"+bobID+"/output", nil, nil)
	page := w.Body.String()
	if w.Code != 200 || !strings.Contains(page, `<pre class="output" id="output">&lt;script&gt;alert(1)&lt;/script&gt;`+"\nready\n</pre>") || strings.Contains(page, "<script>alert") {
		t.Errorf("output page: %d %s", w.Code, page[strings.Index(page, "<main"):])
	}
	// Deny: bob, not an admin, even for his own session.
	if w := bob.do("GET", mainOrigin+"/admin/sessions/"+bobID+"/output", nil, nil); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "alert(1)") {
		t.Errorf("bob read the output page: %d", w.Code)
	}
	var viewed int
	for _, ev := range e.audit.all() {
		if ev.Kind == audit.SessionOutputViewed && ev.Actor == "alice" && ev.Account == "bob" {
			viewed++
		}
	}
	if viewed != 1 {
		t.Errorf("%d output_viewed events, want 1", viewed)
	}
}
