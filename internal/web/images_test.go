package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend"
	"github.com/gkroken/Atelier/internal/launcher"
)

// hostImages is the host's images: present ones are there, others fail to pull.
type hostImages struct {
	mu      sync.Mutex
	present map[string]bool
	pulls   int
	pullOK  bool // pulls succeed (and put the image on the host)
}

func (h *hostImages) InspectImage(_ context.Context, ref string) (backend.Image, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.present[ref] {
		return backend.Image{}, backend.ErrImageNotPresent
	}
	return backend.Image{ID: "sha256:" + ref, Digest: "sha256:d" + strings.Repeat("0", 63), Size: 2254857830, Created: time.Date(2026, 11, 2, 9, 15, 0, 0, time.Local)}, nil
}

func (h *hostImages) PullImage(_ context.Context, ref string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pulls++
	if h.pullOK {
		h.present[ref] = true
		return nil
	}
	return errors.New("manifest unknown")
}

func (h *hostImages) pulled() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pulls
}

// catalogueEnv is newEnv with a running catalogue of entries; present are on the host.
func catalogueEnv(t *testing.T, entries []launcher.ImageEntry, present ...string) (*env, *hostImages) {
	return catalogueEnvAudit(t, &recorder{}, entries, present...)
}

// catalogueEnvAudit is catalogueEnv with the catalogue's events going to rec.
func catalogueEnvAudit(t *testing.T, rec *recorder, entries []launcher.ImageEntry, present ...string) (*env, *hostImages) {
	t.Helper()
	h := &hostImages{present: map[string]bool{}}
	for _, p := range present {
		h.present[p] = true
	}
	c := launcher.NewCatalogue(h, entries, launcher.CatalogueOptions{Audit: rec, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for {
		settled := true
		for _, im := range c.List() {
			settled = settled && im.State != launcher.ImagePulling
		}
		if settled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("catalogue never settled: %+v", c.List())
		}
		time.Sleep(5 * time.Millisecond)
	}
	return newEnvWith(t, c), h
}

// With no ready image for the IDE, Start says the image isn't available (not a server
// error), and starts nothing.
func TestStartWithoutAReadyImage(t *testing.T) {
	e, _ := catalogueEnv(t, []launcher.ImageEntry{{Name: "f", Title: "Fake image", Reference: "reg/fake:1", IDEs: []string{"fake"}}})
	b := e.browser()
	b.signIn("alice", "pw-a")
	w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}}, nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "That image isn") {
		t.Errorf("start: %d %s", w.Code, w.Body.String())
	}
	if got := e.l.List("alice"); len(got) != 0 {
		t.Errorf("started %+v", got)
	}
}

// A ready image is what the session starts from.
func TestStartFromTheCatalogue(t *testing.T) {
	e, _ := catalogueEnv(t, []launcher.ImageEntry{{Name: "f", Title: "Fake image", Reference: "reg/fake:1", IDEs: []string{"fake"}}}, "reg/fake:1")
	b := e.browser()
	b.signIn("alice", "pw-a")
	w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}}, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	if got := e.l.List("alice"); len(got) != 1 || got[0].Image != "reg/fake:1" {
		t.Errorf("started %+v", got)
	}
}

var webEntries = []launcher.ImageEntry{
	{Name: "r", Title: "R 4.5", Description: "Tidyverse and Quarto", Reference: "reg/r:1", IDEs: []string{"fake"}},
	{Name: "py", Title: "Python 3.12", Reference: "reg/py:1", IDEs: []string{"fake", "other"}},
	{Name: "bad", Title: "Broken", Reference: "reg/bad:1", IDEs: []string{"fake"}},
}

// New Session offers the ready images for the IDE, under one field per IDE, first
// checked; a failed image isn't offered. The image chosen is the image started; one
// not ready is refused.
func TestNewSessionOffersReadyImages(t *testing.T) {
	e, _ := catalogueEnv(t, webEntries, "reg/r:1", "reg/py:1")
	b := e.browser()
	b.signIn("alice", "pw-a")
	page := b.do("GET", mainOrigin+"/new", nil, nil).Body.String()
	for _, want := range []string{
		`name="image-fake" value="r" checked`, `name="image-fake" value="py">`, "R 4.5", "Tidyverse and Quarto",
		"form:has(#ide-0:checked) .img-0{display:block}",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("new session page lacks %q", want)
		}
	}
	if strings.Contains(page, `value="bad"`) || strings.Contains(page, "Broken") || strings.Contains(page, "No image for") || strings.Contains(page, " disabled>") {
		t.Errorf("new session page offers the failed image, or says none: %s", page)
	}
	if w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "image-fake": {"py"}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	if got := e.l.List("alice"); len(got) != 1 || got[0].Image != "reg/py:1" {
		t.Errorf("started %+v, want reg/py:1", got)
	}
	// An image sent for another IDE's field is not used for this one.
	if w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "image-other": {"py"}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("start: %d", w.Code)
	}
	for _, name := range []string{"bad", "nope"} {
		w := b.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "image-fake": {name}}, nil)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "That image isn") {
			t.Errorf("image %q: %d", name, w.Code)
		}
	}
	// The second start sent no image for fake, so it got the first ready one, r.
	images := map[string]int{}
	for _, s := range e.l.List("alice") {
		images[s.Image]++
	}
	if len(images) != 2 || images["reg/py:1"] != 1 || images["reg/r:1"] != 1 {
		t.Errorf("session images %v, want one reg/py:1 and one reg/r:1", images)
	}
}

// With no ready image for the IDE: the notice from ui-spec §5.3 and Start disabled.
func TestNewSessionWithoutImages(t *testing.T) {
	e, _ := catalogueEnv(t, webEntries[2:])
	b := e.browser()
	b.signIn("alice", "pw-a")
	page := b.do("GET", mainOrigin+"/new", nil, nil).Body.String()
	if !strings.Contains(page, "No image for Fake is available right now. Try another IDE, or ask your administrator.") ||
		!strings.Contains(page, `<button class="primary" disabled>`) || strings.Contains(page, `name="image-fake"`) {
		t.Errorf("new session page: %s", page)
	}
}

// Without a catalogue (no Images in the launcher) the page has no image fields.
func TestNewSessionWithoutCatalogue(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.signIn("alice", "pw-a")
	page := b.do("GET", mainOrigin+"/new", nil, nil).Body.String()
	if strings.Contains(page, "image-") || strings.Contains(page, " disabled>") {
		t.Errorf("new session page: %s", page)
	}
}

// The admin's image page: every image with one readiness state, the failed one's
// error and Retry; a retired image still used by a session; Retry pulls again and
// records the admin; a ready image can't be retried. Not an admin: 403, and nothing
// is pulled.
func TestAdminImagesPage(t *testing.T) {
	rec := &recorder{}
	e, host := catalogueEnvAudit(t, rec, webEntries, "reg/r:1", "reg/py:1")
	e.policy.admins = map[string]bool{"alice": true}
	admin, bob := e.browser(), e.browser()
	admin.signIn("alice", "pw-a")
	bob.signIn("bob", "pw-b")
	if w := bob.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "image-fake": {"r"}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("start: %d", w.Code)
	}
	pulls := host.pulled()

	for _, p := range []string{"/admin/images"} {
		if w := bob.do("GET", mainOrigin+p, nil, nil); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "reg/bad:1") {
			t.Errorf("bob GET %s: %d", p, w.Code)
		}
	}
	if w := bob.do("POST", mainOrigin+"/admin/images/retry", url.Values{"name": {"bad"}}, nil); w.Code != http.StatusForbidden {
		t.Errorf("bob retry: %d", w.Code)
	}
	if w := admin.do("POST", mainOrigin+"/admin/images/retry", url.Values{"name": {"bad"}}, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}); w.Code != http.StatusForbidden {
		t.Errorf("cross-site retry: %d", w.Code)
	}
	if host.pulled() != pulls {
		t.Fatalf("a refused retry pulled")
	}

	page := admin.do("GET", mainOrigin+"/admin/images", nil, nil).Body.String()
	for _, want := range []string{
		`aria-current="page">Images`, "Images are managed in atelier.yaml",
		`<tr id="img-r">`, "✓ Ready", "1 running · 0 suspended", "Already on the server",
		`<tr id="img-bad">`, "⚠ Pull failed", "manifest unknown", "Check the reference in atelier.yaml",
		`<input type="hidden" name="name" value="bad"><button>Retry pull</button>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("images page lacks %q", want)
		}
	}
	if strings.Count(page, "Retry pull") != 1 || strings.Contains(page, "Retired, still in use") || strings.Contains(page, `http-equiv="refresh"`) {
		t.Errorf("images page: one Retry, no retired section, no refresh expected: %s", page)
	}
	if w := admin.do("POST", mainOrigin+"/admin/images/retry", url.Values{"name": {"r"}}, nil); w.Code != http.StatusConflict {
		t.Errorf("retry of a ready image: %d", w.Code)
	}
	if w := admin.do("POST", mainOrigin+"/admin/images/retry", url.Values{"name": {"nope"}}, nil); w.Code != http.StatusNotFound {
		t.Errorf("retry of an unknown image: %d", w.Code)
	}
	host.mu.Lock()
	host.pullOK = true
	host.mu.Unlock()
	if w := admin.do("POST", mainOrigin+"/admin/images/retry", url.Values{"name": {"bad"}}, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/admin/images" {
		t.Fatalf("retry: %d %s", w.Code, w.Header().Get("Location"))
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(admin.do("GET", mainOrigin+"/new", nil, nil).Body.String(), `value="bad"`) {
		if time.Now().After(deadline) {
			t.Fatal("the retried image never reached the New Session page")
		}
		time.Sleep(5 * time.Millisecond)
	}
	found := false
	for _, ev := range rec.all() {
		if ev.Kind == "image_pull_retry" && ev.Actor == "alice" && ev.Detail["image"] == "bad" {
			found = true
		}
	}
	if !found {
		t.Error("no image_pull_retry event naming alice")
	}
}

// Use counts per reference; sessions on a reference the catalogue no longer lists are
// retired, still in use; a session with no recorded image is neither.
func TestImageUse(t *testing.T) {
	images := []launcher.Image{{ImageEntry: webEntries[0]}, {ImageEntry: webEntries[1]}}
	sessions := []launcher.Session{
		{Image: "reg/r:1", State: launcher.StateRunning},
		{Image: "reg/r:1", State: launcher.StateSuspended},
		{Image: "reg/r:1", State: launcher.StateRunning},
		{Image: "reg/old:2", State: launcher.StateSuspended},
		{Image: "reg/old:1", State: launcher.StateRunning},
		{Image: "", State: launcher.StateRunning},
	}
	inUse, retired := imageUse(images, sessions)
	if got := inUse("reg/r:1"); got != "2 running · 1 suspended" {
		t.Errorf("r: %q", got)
	}
	if got := inUse("reg/py:1"); got != "—" {
		t.Errorf("py: %q", got)
	}
	want := []retiredRow{{"reg/old:1", "1 running · 0 suspended"}, {"reg/old:2", "0 running · 1 suspended"}}
	if len(retired) != 2 || retired[0] != want[0] || retired[1] != want[1] {
		t.Errorf("retired %+v, want %+v", retired, want)
	}
}

// Before the host is looked at, every image is waiting to pull: not offered to
// users, and the admin page reloads itself until that changes.
func TestImagesWaitingToPull(t *testing.T) {
	c := launcher.NewCatalogue(&hostImages{present: map[string]bool{}}, webEntries[:1], launcher.CatalogueOptions{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	e := newEnvWith(t, c) // never Run
	e.policy.admins = map[string]bool{"alice": true}
	b := e.browser()
	b.signIn("alice", "pw-a")
	page := b.do("GET", mainOrigin+"/admin/images", nil, nil).Body.String()
	for _, want := range []string{"⟳ Waiting to pull", "Users will see this image when it", `<meta http-equiv="refresh" content="5">`} {
		if !strings.Contains(page, want) {
			t.Errorf("images page lacks %q", want)
		}
	}
	if strings.Contains(page, "Retry pull") {
		t.Error("Retry offered on a pulling image")
	}
	if page := b.do("GET", mainOrigin+"/new", nil, nil).Body.String(); !strings.Contains(page, "No image for Fake is available right now") {
		t.Errorf("new session page offers a pulling image")
	}
}

// An image's details page (ui-spec §6.3): the configuration entry and state in full,
// size on disk and build date, the sessions using it (linked to their details), and
// the pull history in words. Retry pull there comes back to it. Deny cases: bob gets
// 403 for any image's page; an unknown image is 404; nothing links to a session URL.
func TestAdminImageDetails(t *testing.T) {
	e, host := catalogueEnv(t, webEntries, "reg/r:1", "reg/py:1")
	e.policy.admins = map[string]bool{"alice": true}
	admin, bob := e.browser(), e.browser()
	admin.signIn("alice", "pw-a")
	bob.signIn("bob", "pw-b")
	if w := bob.do("POST", mainOrigin+"/start", url.Values{"ide": {"fake"}, "image-fake": {"r"}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("start: %d", w.Code)
	}
	bobID := e.l.List("bob")[0].ID
	at := time.Date(2026, 11, 3, 14, 2, 0, 0, time.Local)
	e.history.evs = map[string][]audit.Event{"image:r": {
		{At: at.Add(3 * time.Hour), Kind: audit.ImageReady, Detail: map[string]string{"image": "r", "reference": "reg/r:1", "digest": "sha256:feed"}},
		{At: at.Add(2 * time.Hour), Kind: audit.ImagePullRetry, Actor: "alice", Detail: map[string]string{"image": "r", "reference": "reg/r:1"}},
		{At: at.Add(time.Hour), Kind: audit.ImagePullFailed, Detail: map[string]string{"image": "r", "reference": "reg/r:0", "error": "manifest unknown"}},
		{At: at, Kind: audit.ImagePullStart, Detail: map[string]string{"image": "r", "reference": "reg/r:0", "why": "published"}},
	}}

	for _, p := range []string{"/admin/images/r", "/admin/images/bad", "/admin/images/nope"} {
		if w := bob.do("GET", mainOrigin+p, nil, nil); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "reg/") {
			t.Errorf("bob GET %s: %d", p, w.Code)
		}
	}
	for _, p := range []string{"/admin/images/nope", "/admin/images/r/x", "/admin/images/"} {
		if w := admin.do("GET", mainOrigin+p, nil, nil); w.Code != http.StatusNotFound {
			t.Errorf("admin GET %s: %d, want 404", p, w.Code)
		}
	}

	catalogue := admin.do("GET", mainOrigin+"/admin/images", nil, nil).Body.String()
	if !strings.Contains(catalogue, `href="/admin/images/r"`) || !strings.Contains(catalogue, "2.1 GB on disk") {
		t.Errorf("catalogue: no link to the details or no size: %s", catalogue)
	}
	w := admin.do("GET", mainOrigin+"/admin/images/r", nil, nil)
	page := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("details: %d %s", w.Code, page)
	}
	for _, want := range []string{
		"<h1>R 4.5</h1>", "Tidyverse and Quarto", "<code>r</code>", "reg/r:1", "✓ Ready", "2.1 GB", "2 Nov",
		"sha256:d" + strings.Repeat("0", 63), "1 running · 0 suspended",
		`href="/admin/sessions/` + bobID + `"`, "<td>bob</td>",
		"Pull started (published), as reg/r:0", "Pull failed, as reg/r:0", "manifest unknown", "Retry asked for by alice", "Ready", "sha256:feed",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("details lack %q", want)
		}
	}
	if strings.Contains(page, "/s/"+bobID) || strings.Contains(page, "/open/") || strings.Contains(page, "Retry pull") || strings.Contains(page, `http-equiv="refresh"`) {
		t.Errorf("details of a ready image: a session URL, a Retry or a refresh: %s", page)
	}
	if !strings.Contains(admin.do("GET", mainOrigin+"/admin/images/py", nil, nil).Body.String(), "No session uses this image.") {
		t.Error("py: sessions using it")
	}

	bad := admin.do("GET", mainOrigin+"/admin/images/bad", nil, nil).Body.String()
	for _, want := range []string{"⚠ Pull failed", `<pre class="errtext">manifest unknown</pre>`, "Known once the image is on the server", `name="back" value="details"`, "No pulls recorded for this image."} {
		if !strings.Contains(bad, want) {
			t.Errorf("bad's details lack %q", want)
		}
	}
	host.mu.Lock()
	host.pullOK = true
	host.mu.Unlock()
	if w := admin.do("POST", mainOrigin+"/admin/images/retry", url.Values{"name": {"bad"}, "back": {"details"}}, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/admin/images/bad" {
		t.Errorf("retry from the details: %d %q", w.Code, w.Header().Get("Location"))
	}
	e.history.err = errors.New("db down")
	if p := admin.do("GET", mainOrigin+"/admin/images/r", nil, nil).Body.String(); !strings.Contains(p, "The history couldn't be loaded") {
		t.Error("a failing history read isn't said")
	}
}
