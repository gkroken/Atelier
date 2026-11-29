package launcher

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/ide"
)

var bobAcct = Account{Name: "bob", UID: 4400, GID: 4400, Home: "/home/bob"}

// adminLauncher has alice's and bob's sessions running and knut as the only admin.
func adminLauncher(t *testing.T) (l *Launcher, pol *fakePolicy, be *fakeBackend, st *MemStore, rec *recorder, aliceID, bobID string) {
	t.Helper()
	be, st, rec = newFakeBackend(), NewMemStore(), &recorder{}
	l = newLauncherWith(be, st)
	pol = &fakePolicy{admins: map[string]bool{"knut": true}}
	l.opts.Policy, l.opts.Audit = pol, rec
	def, _ := ideServer(t, 200)
	l.lookup = func(string) (ide.Definition, error) { return def, nil }
	a, err := l.Start(context.Background(), alice, def, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := l.Start(context.Background(), bobAcct, def, "")
	if err != nil {
		t.Fatal(err)
	}
	return l, pol, be, st, rec, a.ID, b.ID
}

// The deny cases (CLAUDE.md): a user who isn't an admin, even one acting on their own
// session, gets ErrForbidden from every admin call and changes nothing; so does an
// admin check that fails, and an empty actor. No Policy: nobody is an admin.
func TestAdminDenied(t *testing.T) {
	l, pol, be, _, _, aliceID, bobID := adminLauncher(t)
	ctx := context.Background()
	lifecycle := len(be.lifecycle)
	imgs := newFakeImages()
	imgs.fail["reg/r:1"] = "denied"
	cat := newCatalogue(imgs, testEntries[:1], CatalogueOptions{})
	runCatalogue(t, cat)
	waitFor(t, cat, "r failed", func(by map[string]Image) bool { return by["r"].State == ImageFailed })
	l.opts.Images = cat
	calls := map[string]func(actor string) error{
		"images":        func(a string) error { _, _, err := l.AdminImages(ctx, a); return err },
		"check user":    func(a string) error { _, err := l.AdminCheckUser(ctx, a, "bob"); return err },
		"timeline":      func(a string) error { _, err := l.AdminTimeline(ctx, a, bobID); return err },
		"image":         func(a string) error { _, err := l.AdminImage(ctx, a, "r"); return err },
		"image history": func(a string) error { _, err := l.AdminImageHistory(ctx, a, "r"); return err },
		"check self":    func(a string) error { _, err := l.AdminCheckUser(ctx, a, a); return err },
		"retry image":   func(a string) error { return l.RetryImage(ctx, a, "r") },
		"list":          func(a string) error { _, err := l.AdminList(ctx, a); return err },
		"get":           func(a string) error { _, err := l.AdminGet(ctx, a, bobID); return err },
		"get own":       func(a string) error { _, err := l.AdminGet(ctx, a, aliceID); return err },
		"suspend":       func(a string) error { return l.AdminSuspend(ctx, a, bobID) },
		"terminate":     func(a string) error { return l.Terminate(ctx, a, bobID, "") },
		"terminate own": func(a string) error { return l.Terminate(ctx, a, aliceID, "") },
	}
	for name, call := range calls {
		for _, actor := range []string{"alice", "bob", ""} {
			if err := call(actor); !errors.Is(err, ErrForbidden) {
				t.Errorf("%s as %q: %v, want ErrForbidden", name, actor, err)
			}
		}
	}
	pol.adminErr = errors.New("sssd down")
	pol.admins["alice"] = true // would be a yes, but the check failed
	for name, call := range calls {
		if err := call("knut"); err == nil {
			t.Errorf("%s with a failing admin check succeeded", name)
		}
	}
	if got := imgs.pulled(); len(got) != 1 {
		t.Errorf("a denied retry pulled: %v", got)
	}
	if len(be.removed) != 0 || len(be.lifecycle) != lifecycle {
		t.Errorf("a denied call changed something: removed %v, lifecycle %v", be.removed, be.lifecycle)
	}
	for _, id := range []string{aliceID, bobID} {
		if s, ok := l.Get(map[string]string{aliceID: "alice", bobID: "bob"}[id], id); !ok || s.State != StateRunning {
			t.Errorf("%s after denied calls: %+v %v", id, s, ok)
		}
	}
	l.opts.Policy = nil
	if yes, err := l.IsAdmin(ctx, "knut"); yes || err != nil {
		t.Errorf("no policy: IsAdmin = %v, %v", yes, err)
	}
}

// An admin lists everyone's sessions, suspends one (the row says by an admin, the
// event names the admin) and terminates another (ended as admin, event with actor).
// An unknown session is ErrNotFound.
func TestAdminActions(t *testing.T) {
	l, _, be, st, rec, aliceID, bobID := adminLauncher(t)
	ctx := context.Background()
	all, err := l.AdminList(ctx, "knut")
	if err != nil || len(all) != 2 {
		t.Fatalf("list: %v %v", all, err)
	}
	if err := l.AdminSuspend(ctx, "knut", bobID); err != nil {
		t.Fatal(err)
	}
	if s, _ := l.Get("bob", bobID); s.State != StateSuspended || s.SuspendedBy != SuspendedByAdmin || st.recs[bobID].SuspendedBy != SuspendedByAdmin {
		t.Errorf("after admin suspend: %+v", s)
	}
	if err := l.Terminate(ctx, "knut", aliceID, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Get("alice", aliceID); ok || len(be.removed) != 1 {
		t.Errorf("after terminate: listed %v, removed %v", ok, be.removed)
	}
	if r, ok := st.ended[aliceID]; !ok || r != EndAdmin {
		t.Errorf("ended as %q", r)
	}
	var sawSuspend, sawTerminate bool
	rec.mu.Lock()
	for _, e := range rec.events {
		switch {
		case e.Kind == audit.SessionSuspend && e.Session == bobID:
			sawSuspend = e.Actor == "knut" && e.Account == "bob" && e.Detail["by"] == "admin"
		case e.Kind == audit.SessionTerminate && e.Session == aliceID:
			sawTerminate = e.Actor == "knut" && e.Account == "alice"
		}
	}
	rec.mu.Unlock()
	if !sawSuspend || !sawTerminate {
		t.Errorf("events: suspend %v, terminate %v: %+v", sawSuspend, sawTerminate, rec.events)
	}
	if err := l.Terminate(ctx, "knut", "nosuchsession", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown session: %v", err)
	}
}

// An admin's lookup of a user is the launcher's own Grant for them, whether they are
// an admin, and their sessions now: running (resuming included) and suspended.
func TestAdminCheckUser(t *testing.T) {
	l, pol, _, _, _, _, bobID := adminLauncher(t)
	ctx := context.Background()
	want := Grant{Limited: true, Profiles: []Profile{{Name: "small", Title: "Small", CPUs: 1, Memory: 2 << 30}}, Cap: 6, CapGroup: "hpc", More: true}
	pol.grants = map[string]Grant{"bob": want}
	if err := l.AdminSuspend(ctx, "knut", bobID); err != nil {
		t.Fatal(err)
	}
	c, err := l.AdminCheckUser(ctx, "knut", "bob")
	enforced, _ := l.Grant(ctx, "bob")
	if err != nil || c.Admin || c.Running != 0 || c.Suspended != 1 || c.Grant.Cap != enforced.Cap ||
		c.Grant.CapGroup != "hpc" || len(c.Grant.Profiles) != 1 || c.Grant.Profiles[0] != enforced.Profiles[0] {
		t.Errorf("bob: %+v, %v; enforced %+v", c, err, enforced)
	}
	if c, err := l.AdminCheckUser(ctx, "knut", "knut"); err != nil || !c.Admin || c.Running+c.Suspended != 0 {
		t.Errorf("knut: %+v, %v", c, err)
	}
	pol.err = errors.New("sssd down")
	if _, err := l.AdminCheckUser(ctx, "knut", "bob"); err == nil {
		t.Error("a failing grant lookup gave an answer")
	}
}

// fakeHistory is a History with fixed events.
type fakeHistory struct {
	got []string // "id limit" per call
	evs []audit.Event
	err error
}

func (h *fakeHistory) ForSession(_ context.Context, id string, limit int) ([]audit.Event, error) {
	h.got = append(h.got, id+" "+strconv.Itoa(limit))
	return h.evs, h.err
}

func (h *fakeHistory) ForImage(_ context.Context, name string, limit int) ([]audit.Event, error) {
	h.got = append(h.got, "image "+name+" "+strconv.Itoa(limit))
	return h.evs, h.err
}

// An admin reads a session's timeline from the History, at most TimelineLimit events;
// with no History it is empty; a failing read is an error. A denied caller never
// reaches the History (TestAdminDenied).
func TestAdminTimeline(t *testing.T) {
	l, _, _, _, _, _, bobID := adminLauncher(t)
	ctx := context.Background()
	if evs, err := l.AdminTimeline(ctx, "knut", bobID); err != nil || evs != nil {
		t.Errorf("no history: %v %v", evs, err)
	}
	h := &fakeHistory{evs: []audit.Event{{Kind: audit.SessionStart, Session: bobID}}}
	l.opts.History = h
	if _, err := l.AdminTimeline(ctx, "bob", bobID); !errors.Is(err, ErrForbidden) || len(h.got) != 0 {
		t.Errorf("denied: %v, history read %v", err, h.got)
	}
	evs, err := l.AdminTimeline(ctx, "knut", bobID)
	if err != nil || len(evs) != 1 || len(h.got) != 1 || h.got[0] != bobID+" "+strconv.Itoa(TimelineLimit) {
		t.Errorf("timeline %v %v, reads %v", evs, err, h.got)
	}
	h.err = errors.New("db down")
	if _, err := l.AdminTimeline(ctx, "knut", bobID); err == nil {
		t.Error("a failing read gave a timeline")
	}
}

// An admin reads one image, and its history from the History, at most TimelineLimit
// events; an image not in the catalogue, or no catalogue, is ErrNotFound. Denied
// callers: TestAdminDenied.
func TestAdminImage(t *testing.T) {
	l, _, _, _, _, _, _ := adminLauncher(t)
	ctx := context.Background()
	if _, err := l.AdminImage(ctx, "knut", "r"); !errors.Is(err, ErrNotFound) {
		t.Errorf("no catalogue: %v, want ErrNotFound", err)
	}
	cat := newCatalogue(newFakeImages("reg/r:1"), testEntries[:1], CatalogueOptions{})
	runCatalogue(t, cat)
	waitFor(t, cat, "r ready", func(by map[string]Image) bool { return by["r"].State == ImageReady })
	l.opts.Images = cat
	if im, err := l.AdminImage(ctx, "knut", "r"); err != nil || im.Reference != "reg/r:1" || im.Size == 0 {
		t.Errorf("image r: %+v %v", im, err)
	}
	if _, err := l.AdminImage(ctx, "knut", "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown image: %v, want ErrNotFound", err)
	}
	if evs, err := l.AdminImageHistory(ctx, "knut", "r"); err != nil || evs != nil {
		t.Errorf("no history: %v %v", evs, err)
	}
	h := &fakeHistory{evs: []audit.Event{{Kind: audit.ImageReady}}}
	l.opts.History = h
	evs, err := l.AdminImageHistory(ctx, "knut", "r")
	if err != nil || len(evs) != 1 || len(h.got) != 1 || h.got[0] != "image r "+strconv.Itoa(TimelineLimit) {
		t.Errorf("history %v %v, reads %v", evs, err, h.got)
	}
	h.err = errors.New("db down")
	if _, err := l.AdminImageHistory(ctx, "knut", "r"); err == nil {
		t.Error("a failing read gave a history")
	}
}

// An admin sees the catalogue and retries a failed image.
func TestAdminImages(t *testing.T) {
	l, _, _, _, rec, _, _ := adminLauncher(t)
	ctx := context.Background()
	if im, _, err := l.AdminImages(ctx, "knut"); err != nil || im != nil {
		t.Errorf("no catalogue: %v, %v", im, err)
	}
	if err := l.RetryImage(ctx, "knut", "r"); !errors.Is(err, ErrNotFound) {
		t.Errorf("no catalogue: retry %v, want ErrNotFound", err)
	}
	imgs := newFakeImages()
	imgs.fail["reg/r:1"] = "denied"
	cat := newCatalogue(imgs, testEntries[:1], CatalogueOptions{BuiltIn: true, Audit: rec})
	runCatalogue(t, cat)
	waitFor(t, cat, "r failed", func(by map[string]Image) bool { return by["r"].State == ImageFailed })
	l.opts.Images = cat
	images, builtIn, err := l.AdminImages(ctx, "knut")
	if err != nil || !builtIn || len(images) != 1 || images[0].State != ImageFailed {
		t.Fatalf("AdminImages = %+v, %v, %v", images, builtIn, err)
	}
	delete(imgs.fail, "reg/r:1")
	if err := l.RetryImage(ctx, "knut", "r"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, cat, "r ready", func(by map[string]Image) bool { return by["r"].State == ImageReady })
	if got := l.ImagesFor("rstudio"); len(got) != 1 || got[0].Name != "r" || !l.HasCatalogue() {
		t.Errorf("ImagesFor(rstudio) = %+v", got)
	}
}

// An administrator's message reaches the owner as a notice, cleaned, and in the
// event; only the owner sees it and only the owner can dismiss it; a quit leaves none.
func TestTerminateMessageAndNotice(t *testing.T) {
	l, _, _, _, rec, aliceID, bobID := adminLauncher(t)
	ctx := context.Background()
	if err := l.Terminate(ctx, "knut", aliceID, "  Host maintenance\ttonight,\n\nplease save.  "); err != nil {
		t.Fatal(err)
	}
	const want = "Host maintenance tonight, please save."
	ns, err := l.Notices(ctx, "alice")
	if err != nil || len(ns) != 1 || ns[0].ID != aliceID || ns[0].Message != want || ns[0].IDE == "" {
		t.Fatalf("alice's notices: %+v %v", ns, err)
	}
	if ns, _ := l.Notices(ctx, "bob"); len(ns) != 0 {
		t.Errorf("bob sees alice's notice: %+v", ns)
	}
	var msg string
	for _, e := range rec.all() {
		if e.Kind == audit.SessionTerminate && e.Session == aliceID {
			msg = e.Detail["message"]
		}
	}
	if msg != want {
		t.Errorf("event message %q", msg)
	}
	// Deny: bob can't dismiss alice's notice.
	if err := l.DismissNotice(ctx, "bob", aliceID); err != nil {
		t.Fatal(err)
	}
	if ns, _ := l.Notices(ctx, "alice"); len(ns) != 1 {
		t.Fatalf("bob dismissed alice's notice: %+v", ns)
	}
	if err := l.DismissNotice(ctx, "alice", aliceID); err != nil {
		t.Fatal(err)
	}
	if ns, _ := l.Notices(ctx, "alice"); len(ns) != 0 {
		t.Errorf("dismissed, still shown: %+v", ns)
	}
	// A quit by the owner, and a terminate without a message: no message stored, and a
	// quit gives no notice.
	if err := l.Quit(ctx, "bob", bobID); err != nil {
		t.Fatal(err)
	}
	if ns, _ := l.Notices(ctx, "bob"); len(ns) != 0 {
		t.Errorf("a quit gave a notice: %+v", ns)
	}
}

func TestCleanMessage(t *testing.T) {
	long := strings.Repeat("é", MaxMessage+20)
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"   \n\t ", ""},
		{"Back at 9", "Back at 9"},
		{"a\x00b\x1b[31mc", "a b [31mc"},
		{"one\r\ntwo   three", "one two three"},
		{"bad \xff byte", "bad byte"},
		{long, strings.Repeat("é", MaxMessage)},
		{strings.Repeat("a", MaxMessage-1) + " b", strings.Repeat("a", MaxMessage-1)}, // no trailing space
	} {
		got := CleanMessage(c.in)
		if got != c.want || utf8.RuneCountInString(got) > MaxMessage {
			t.Errorf("CleanMessage(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
