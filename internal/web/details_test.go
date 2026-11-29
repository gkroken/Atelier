package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/config"
	"github.com/gkroken/Atelier/internal/launcher"
)

// history is a launcher.History that returns what the test recorded for a session.
type history struct {
	mu  sync.Mutex
	evs map[string][]audit.Event
	err error
}

func (h *history) ForSession(_ context.Context, id string, _ int) ([]audit.Event, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.evs[id], h.err
}

// ForImage returns what the test recorded under "image:<name>".
func (h *history) ForImage(_ context.Context, name string, _ int) ([]audit.Event, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.evs["image:"+name], h.err
}

// The session details page (ui-spec §6.2): owner with account ID, IDE, image, profile
// and limits, folder, the timeline in words, and the actions open to the session now.
// Nothing on it opens the IDE or links to the session's URL (acceptance 3).
func TestAdminSessionDetails(t *testing.T) {
	e, admin, _, bobID := adminEnv(t)
	at := time.Date(2026, 11, 3, 14, 2, 0, 0, time.Local)
	e.history.evs = map[string][]audit.Event{bobID: {
		{At: at.Add(2 * time.Hour), Kind: audit.SessionResume, Account: "bob"},
		{At: at.Add(time.Hour), Kind: audit.SessionSuspend, Account: "bob", Actor: "alice", Detail: map[string]string{"by": "admin"}},
		{At: at, Kind: audit.SessionStart, Account: "bob", Detail: map[string]string{"image": "fake:1"}},
		{At: at, Kind: audit.SessionStartFailed, Account: "bob", Detail: map[string]string{"error": "IDE didn't respond"}},
	}}
	w := admin.do("GET", mainOrigin+"/admin/sessions/"+bobID, nil, nil)
	page := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("details: %d %s", w.Code, page)
	}
	for _, want := range []string{
		"<h1>Fake</h1>", "bob <span class=\"mono\">(account ID 1002)</span>", "Running ", `href="/admin/suspend?id=` + bobID + `"`,
		`href="/admin/terminate?id=` + bobID + `"`, "fake:1", "Home folder", bobID[:8], "Resumed by bob",
		"Suspended by alice (administrator)", "Started by bob", `<li class="problem">`, "Start failed", "IDE didn&#39;t respond",
		`<a href="/admin/sessions">Sessions</a>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("details lack %q", want)
		}
	}
	main := page[strings.Index(page, "<main"):]
	for _, bad := range []string{"/open/", sessionsHost, "/s/" + bobID} {
		if strings.Contains(main, bad) {
			t.Errorf("the details page links into the session: %q", bad)
		}
	}
	// The overview links to it; suspended, only Terminate is offered.
	if !strings.Contains(admin.do("GET", mainOrigin+"/admin/sessions", nil, nil).Body.String(), `href="/admin/sessions/`+bobID+`"`) {
		t.Error("the overview doesn't link to the details")
	}
	admin.do("POST", mainOrigin+"/admin/suspend", map[string][]string{"id": {bobID}}, nil)
	page = admin.do("GET", mainOrigin+"/admin/sessions/"+bobID, nil, nil).Body.String()
	if strings.Contains(page, "/admin/suspend?id=") || !strings.Contains(page, "/admin/terminate?id="+bobID) || !strings.Contains(page, "by an administrator") {
		t.Errorf("suspended: wrong actions or state")
	}
	// Unknown session: 404. A failing timeline says so; the page still renders.
	if w := admin.do("GET", mainOrigin+"/admin/sessions/nosuchsession", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("unknown session: %d", w.Code)
	}
	e.history.err = errors.New("db down")
	if page := admin.do("GET", mainOrigin+"/admin/sessions/"+bobID, nil, nil).Body.String(); !strings.Contains(page, "timeline couldn") || !strings.Contains(page, "<h1>Fake</h1>") {
		t.Errorf("failing timeline: %s", page)
	}
}

// Someone who isn't an admin gets 403 for any session's details, their own included,
// and the timeline is never read for them.
func TestAdminSessionDetailsDenied(t *testing.T) {
	e, _, bob, bobID := adminEnv(t)
	e.history.evs = map[string][]audit.Event{bobID: {{Kind: audit.SessionStart, Account: "bob", Detail: map[string]string{"image": "secret-ref"}}}}
	for _, p := range []string{"/admin/sessions/" + bobID, "/admin/sessions/nosuchsession"} {
		w := bob.do("GET", mainOrigin+p, nil, nil)
		if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "secret-ref") || strings.Contains(w.Body.String(), "Timeline") {
			t.Errorf("bob GET %s: %d", p, w.Code)
		}
	}
}

// A profile changed in atelier.yaml since the session started is flagged (acceptance
// 4); one removed says so; unchanged says nothing.
func TestProfileNote(t *testing.T) {
	s := launcher.Session{Profile: "small", CPUs: 2, Memory: 8 << 30}
	for want, lim := range map[string]config.Limits{
		"":                     {Profiles: []config.Profile{{Name: "small", CPUs: 2, Memory: "8GiB"}}},
		"(now 4 CPUs · 32 GB)": {Profiles: []config.Profile{{Name: "small", CPUs: 4, Memory: "32GiB"}}},
		"This profile is no longer in atelier.yaml.": {Profiles: []config.Profile{{Name: "large", CPUs: 2, Memory: "8GiB"}}},
	} {
		got := profileNote(lim, s)
		if (want == "" && got != "") || !strings.Contains(got, want) {
			t.Errorf("profileNote = %q, want %q", got, want)
		}
	}
	if got := profileNote(config.Limits{}, launcher.Session{}); got != "" {
		t.Errorf("no profile: %q", got)
	}
}

// Every session event kind reads as a sentence; problems are marked.
func TestTimelineText(t *testing.T) {
	for _, tc := range []struct {
		ev      audit.Event
		text    string
		problem bool
	}{
		{audit.Event{Kind: audit.SessionStart, Account: "bob"}, "Started by bob", false},
		{audit.Event{Kind: audit.SessionStartFailed, Detail: map[string]string{"error": "x"}}, "Start failed", true},
		{audit.Event{Kind: audit.SessionSuspend, Account: "bob", Detail: map[string]string{"by": "user"}}, "Suspended by bob", false},
		{audit.Event{Kind: audit.SessionSuspend, Detail: map[string]string{"by": "idle"}}, "Suspended after being idle", false},
		{audit.Event{Kind: audit.SessionSuspend, Detail: map[string]string{"by": "idle-program", "unused": "12h3m0s"}}, "Suspended after 12 h unused; a program left running in it was stopped", false},
		{audit.Event{Kind: audit.SessionSuspend, Detail: map[string]string{"by": "idle-program"}}, "Suspended after a long time unused; a program left running in it was stopped", false},
		{audit.Event{Kind: audit.SessionSuspend, Actor: "knut", Detail: map[string]string{"by": "admin"}}, "Suspended by knut (administrator)", false},
		{audit.Event{Kind: audit.SessionResume, Account: "bob"}, "Resumed by bob", false},
		{audit.Event{Kind: audit.SessionQuit, Account: "bob"}, "Quit by bob", false},
		{audit.Event{Kind: audit.SessionQuit, Detail: map[string]string{"finished_at_startup": "true"}}, "Quit, finished when Atelier started", false},
		{audit.Event{Kind: audit.SessionTerminate, Actor: "knut"}, "Terminated by knut (administrator)", true},
		{audit.Event{Kind: audit.SessionOutputViewed, Account: "bob", Actor: "alice"}, "Output viewed by alice", false},
		{audit.Event{Kind: audit.SessionKeepRunning, Account: "bob", Detail: map[string]string{"until": "off"}}, "Keep running turned off by bob", false},
		{audit.Event{Kind: audit.SessionKeepRunning, Account: "bob", Detail: map[string]string{"until": "nonsense"}}, "Kept running by bob", false},
		{audit.Event{Kind: audit.SessionAdopted}, "Listed again after Atelier restarted", false},
		{audit.Event{Kind: audit.SessionEnded, Detail: map[string]string{"reason": "container gone"}}, "Ended when Atelier started", true},
		{audit.Event{Kind: audit.ContainerRemoved, Detail: map[string]string{"why": "leftover"}}, "Container removed", false},
		{audit.Event{Kind: "something_new"}, "something_new", false},
	} {
		if got := timelineText(tc.ev); got.Text != tc.text || got.Problem != tc.problem {
			t.Errorf("%s: %+v, want %q problem=%v", tc.ev.Kind, got, tc.text, tc.problem)
		}
	}
}

// A terminate with a message shows it as the entry's detail, addressed to the owner.
func TestTimelineTerminateMessage(t *testing.T) {
	got := timelineText(audit.Event{Kind: audit.SessionTerminate, Actor: "knut", Account: "bob", Detail: map[string]string{"message": "Back at 9"}})
	if got.Text != "Terminated by knut (administrator)" || got.Detail != "Message to bob: “Back at 9”" {
		t.Errorf("%+v", got)
	}
}

// A session the owner suspended reads "by the owner" on the admin pages, never "by
// you" (which there would mean the admin).
func TestAdminPagesSayByTheOwner(t *testing.T) {
	_, admin, bob, bobID := adminEnv(t)
	bob.do("POST", mainOrigin+"/suspend", map[string][]string{"id": {bobID}}, nil)
	for _, p := range []string{"/admin/sessions", "/admin/sessions/" + bobID} {
		page := admin.do("GET", mainOrigin+p, nil, nil).Body.String()
		if !strings.Contains(page, "by the owner") || strings.Contains(page, "by you") {
			t.Errorf("%s: want \"by the owner\"", p)
		}
	}
}

// Admin pages name a profile by its title in atelier.yaml, as users saw it; a profile
// no longer configured keeps its name.
func TestProfileTitle(t *testing.T) {
	lim := config.Limits{Profiles: []config.Profile{{Name: "small", Title: "Small"}, {Name: "bare"}}}
	for name, want := range map[string]string{"small": "Small", "bare": "bare", "gone": "gone"} {
		if got := profileTitle(lim, name); got != want {
			t.Errorf("profileTitle(%q) = %q, want %q", name, got, want)
		}
	}
}
