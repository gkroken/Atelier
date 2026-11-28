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
	ID, Mark, IDE, Started   string
	StateText, Icon, Class   string
	Running, Suspended, Busy bool
}

func (f *Front) definition(name string) ide.Definition {
	if d, err := f.o.LookupIDE(name); err == nil {
		return d
	}
	return ide.Definition{Name: name, Title: name, Mark: strings.ToUpper(name[:min(1, len(name))])}
}

func (f *Front) row(s launcher.Session) row {
	d := f.definition(s.IDE)
	r := row{ID: s.ID, Mark: d.Mark, IDE: d.Title, Started: "Started " + f.when(s.Started)}
	switch {
	case s.Doing != "":
		r.Busy, r.Icon, r.Class = true, "◐", "busy"
		r.StateText = map[string]string{launcher.DoingSuspend: "Suspending…", launcher.DoingResume: "Resuming…"}[s.Doing]
	case s.State == launcher.StateSuspended:
		r.Suspended, r.Icon, r.Class, r.StateText = true, "❚❚", "suspended", "Suspended "+ago(f.now(), s.Since)
	default:
		r.Running, r.Icon, r.Class, r.StateText = true, "●", "running", "Running"
	}
	return r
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

// home renders the dashboard: running (and busy) sessions, then suspended, each
// newest first (ui-spec §5.2).
func (f *Front) home(w http.ResponseWriter, user string) {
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
		"RunningCount": len(running), "IDEList": listWords(titles),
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
	data := map[string]any{"User": user, "Session": s, "Action": action, "IDE": d.Title, "Keeps": d.SuspendKeeps}
	if action == "suspend" {
		data["Title"], data["Confirm"] = "Suspend "+d.Title+"?", "Suspend session"
	} else {
		data["Title"], data["Confirm"] = "Quit "+d.Title+"?", "Quit session"
	}
	f.render(w, http.StatusOK, confirmPage, data)
}
