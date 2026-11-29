package web

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gkroken/Atelier/internal/ide"
	"github.com/gkroken/Atelier/internal/launcher"
)

// row is one session as the dashboard shows it.
type row struct {
	ID, Mark, Tint, IDE      string
	Started                  string
	Name                     string // the user's name for it, else the IDE's title
	Folder                   string // "~/projects/thesis"; empty for the home
	Named                    bool
	StateText, Icon, Class   string
	Running, Suspended, Busy bool
	Idle                     string // "Suspends after 4 h idle" on a running session; else empty
	KeepFor                  string // "7 days": Keep running is offered for this long; empty: not offered
	Kept                     bool   // Keep running is on (Idle then says until when)
}

func (f *Front) definition(name string) ide.Definition {
	if d, err := f.o.LookupIDE(name); err == nil {
		return d
	}
	return ide.Definition{Name: name, Title: name, Mark: strings.ToUpper(name[:min(1, len(name))])}
}

func (f *Front) row(s launcher.Session) row {
	d := f.definition(s.IDE)
	r := row{ID: s.ID, Mark: d.Mark, Tint: d.Tint, IDE: d.Title, Started: "Started " + f.when(s.Started), Name: d.Title}
	if s.Name != "" {
		r.Name, r.Named = s.Name, true
	}
	if s.Folder != "" {
		r.Folder = "~/" + s.Folder
	}
	switch {
	case s.Doing != "":
		r.Busy, r.Icon, r.Class = true, "◐", "busy"
		r.StateText = map[string]string{launcher.DoingSuspend: "Suspending…", launcher.DoingResume: "Resuming…"}[s.Doing]
	case s.State == launcher.StateSuspended:
		r.Suspended, r.Icon, r.Class, r.StateText = true, "❚❚", "suspended", "Suspended "+ago(f.now(), s.Since)+suspendedBy[s.SuspendedBy]
	default:
		r.Running, r.Icon, r.Class, r.StateText = true, "●", "running", "Running"
		r.Idle = idleText(f.o.Launcher.IdleAfter(s))
	}
	if d := f.o.Launcher.KeepFor(s); d > 0 && !r.Busy {
		r.KeepFor = durText(d)
		if s.KeepUntil.After(f.now()) {
			r.Kept = true
			if r.Running {
				r.Idle = "Kept running until " + f.when(s.KeepUntil)
			}
		}
	}
	return r
}

// idleText says when the idle timer suspends a session: "Suspends after 4 h idle";
// empty if it never does.
func idleText(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return "Suspends after " + durText(d) + " idle"
}

// durText is a timeout as people write it: "4 h", "90 min", "2 days".
func durText(d time.Duration) string {
	switch {
	case d >= 48*time.Hour && d%(24*time.Hour) == 0:
		return strconv.Itoa(int(d/(24*time.Hour))) + " days"
	case d%time.Hour == 0:
		return strconv.Itoa(int(d/time.Hour)) + " h"
	}
	return strconv.Itoa(int(d.Round(time.Minute)/time.Minute)) + " min"
}

// suspendedBy is the end of a suspended row's state: who suspended it, if known.
var suspendedBy = map[string]string{
	launcher.SuspendedByUser:        " by you",
	launcher.SuspendedByIdle:        " after being idle",
	launcher.SuspendedByIdleProgram: " after a long time unused; a program left running in it was stopped",
	launcher.SuspendedByAdmin:       " by an administrator",
}

// ago says how long before now t was, in the words a person would use.
func ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case t.IsZero():
		return ""
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int(d/time.Minute), "minute") + " ago"
	case d < 24*time.Hour:
		return plural(int(d/time.Hour), "hour") + " ago"
	case d < 48*time.Hour:
		return "yesterday"
	}
	return plural(int(d/(24*time.Hour)), "day") + " ago"
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(n) + " " + unit + "s"
}

// when is a time of day for today, else a date as well.
func (f *Front) when(t time.Time) string {
	now := f.now()
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("15:04")
	}
	return t.Format("2 Jan, 15:04")
}

// limitsView is what the pages say about the user's cap: "2 of 4 running", and the
// notice at the cap (ui-spec §5.2, §5.3).
type limitsView struct {
	Running, Cap int
	AtCap        bool
	Grant        launcher.Grant
	LoadErr      bool // the grant couldn't be decided: say so, offer nothing
}

func (f *Front) limits(r *http.Request, user string, sessions []launcher.Session) limitsView {
	v := limitsView{}
	for _, s := range sessions {
		if s.State == launcher.StateRunning || s.Doing == launcher.DoingResume {
			v.Running++
		}
	}
	g, err := f.o.Launcher.Grant(r.Context(), user)
	if err != nil {
		f.o.Logger.Error("load what the user may start", "user", user, "err", err)
		v.LoadErr = true
		return v
	}
	v.Grant, v.Cap = g, g.Cap
	v.AtCap = g.Cap > 0 && v.Running >= g.Cap
	return v
}

// profileView is one size on the New Session page.
type profileView struct {
	Name, Title, Spec string
}

// sizeText is a profile's limits in words: "4 CPUs · 16 GB".
func sizeText(p launcher.Profile) string {
	return cpuText(p.CPUs) + " · " + memText(p.Memory)
}

// cpuText is a CPU count in words: "1 CPU", "4 CPUs".
func cpuText(n int) string {
	if n == 1 {
		return "1 CPU"
	}
	return strconv.Itoa(n) + " CPUs"
}

// memText is a memory size in words: whole GB, else MB.
func memText(b int64) string {
	if b%(1<<30) == 0 {
		return strconv.FormatInt(b>>30, 10) + " GB"
	}
	return strconv.FormatInt(b>>20, 10) + " MB"
}

// newSession renders the New Session page (ui-spec §5.3): the IDE, and the sizes the
// user may choose, smallest first and the smallest chosen. At the cap, with nothing
// granted, or when the grant can't be loaded, the page says so and Start is off. The
// launcher decides again on submit; this page only explains.
func (f *Front) newSession(w http.ResponseWriter, r *http.Request, user string) {
	lv := f.limits(r, user, f.o.Launcher.List(user))
	var profiles []profileView
	for _, p := range lv.Grant.Profiles {
		profiles = append(profiles, profileView{Name: p.Name, Title: p.Title, Spec: sizeText(p)})
	}
	none := lv.Grant.Limited && len(profiles) == 0
	choices, anyImage := f.ideImages()
	f.render(w, http.StatusOK, newPage, map[string]any{
		"User": user, "Admin": f.isAdmin(r, user), "IDEs": choices, "Catalogue": f.o.Launcher.HasCatalogue(), "Limits": lv, "Profiles": profiles, "MaxName": launcher.MaxNameLen,
		"NoneGranted": none, "Off": lv.AtCap || lv.LoadErr || none || !anyImage,
	})
}

// ideChoice is an IDE in the New Session dialog with the ready images that provide it
// (D4), in configuration order.
type ideChoice struct {
	ide.Definition
	Images []imageChoice
}

type imageChoice struct{ Name, Title, Description string }

// ideImages is the IDEs a user may start with their ready images, and whether any
// IDE can be started at all. Without a catalogue every IDE can, with its own image.
func (f *Front) ideImages() ([]ideChoice, bool) {
	var out []ideChoice
	anyImage := !f.o.Launcher.HasCatalogue()
	for _, d := range f.ideChoices() {
		c := ideChoice{Definition: d}
		for _, im := range f.o.Launcher.ImagesFor(d.Name) {
			c.Images = append(c.Images, imageChoice{Name: im.Name, Title: im.Title, Description: im.Description})
		}
		anyImage = anyImage || len(c.Images) > 0
		out = append(out, c)
	}
	return out, anyImage
}

// home renders the dashboard: running (and busy) sessions, then suspended, each
// newest first (ui-spec §5.2).
func (f *Front) home(w http.ResponseWriter, r *http.Request, user string) {
	sessions := f.o.Launcher.List(user)
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].Started.After(sessions[j].Started) })
	var running, suspended []row
	for _, s := range sessions {
		r := f.row(s)
		if r.Suspended {
			suspended = append(suspended, r)
		} else {
			running = append(running, r)
		}
	}
	var titles []string
	for _, d := range f.ideChoices() {
		titles = append(titles, d.Title)
	}
	f.render(w, http.StatusOK, homePage, map[string]any{
		"User": user, "Rows": len(sessions) > 0, "Running": running, "Suspended": suspended,
		"Notices": f.notices(r, user),
		"Limits":  f.limits(r, user, sessions), "IDEList": listWords(titles),
		"Admin": f.isAdmin(r, user),
	})
}

// ideChoices is the IDEs a user may start, in the registry's order.
func (f *Front) ideChoices() []ide.Definition {
	var out []ide.Definition
	for _, name := range f.o.IDEs() {
		if d, err := f.o.LookupIDE(name); err == nil {
			out = append(out, d)
		}
	}
	return out
}

// listWords joins "a", "b" and "c" as "a, b or c".
func listWords(w []string) string {
	switch len(w) {
	case 0:
		return "a session"
	case 1:
		return w[0]
	}
	return strings.Join(w[:len(w)-1], ", ") + " or " + w[len(w)-1]
}

// confirm renders the suspend or quit confirmation for user's session id, if that
// action is available for it now; otherwise back to the dashboard.
func (f *Front) confirm(w http.ResponseWriter, r *http.Request, user, action string) {
	s, ok := f.owned(user, r.URL.Query().Get("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if s.Doing != "" || (action == "suspend" && s.State != launcher.StateRunning) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	d := f.definition(s.IDE)
	data := map[string]any{"User": user, "Admin": f.isAdmin(r, user), "Session": s, "Action": action, "IDE": d.Title, "Keeps": d.SuspendKeeps}
	what := d.Title
	if s.Name != "" {
		what = "“" + s.Name + "”"
	}
	if action == "rename" {
		data["Title"] = "Rename " + what
		f.render(w, http.StatusOK, renamePage, data)
		return
	}
	if action == "suspend" {
		data["Title"], data["Confirm"] = "Suspend "+what+"?", "Suspend session"
	} else {
		data["Title"], data["Confirm"] = "Quit "+what+"?", "Quit session"
	}
	f.render(w, http.StatusOK, confirmPage, data)
}

// noticeView is one "an administrator ended your session" notice (ui-spec §5.2).
type noticeView struct {
	ID, Name, At, Message string
}

// notices is user's undismissed notices from the last day. If they can't be read,
// the page goes on without them (logged): they matter less than the sessions.
func (f *Front) notices(r *http.Request, user string) []noticeView {
	ns, err := f.o.Launcher.Notices(r.Context(), user)
	if err != nil {
		f.o.Logger.Error("load notices", "user", user, "err", err)
		return nil
	}
	var out []noticeView
	for _, n := range ns {
		name := n.Name
		if name == "" {
			name = f.definition(n.IDE).Title
		}
		out = append(out, noticeView{ID: n.ID, Name: name, At: f.when(n.Ended), Message: n.Message})
	}
	return out
}
