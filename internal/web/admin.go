package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gkroken/Atelier/internal/launcher"
)

// admin serves everything under /admin (ui-spec §6). Whether the user is an
// administrator is decided first, by the launcher, for every path: anyone else gets
// 403 for every page and every action, including paths that don't exist, so nothing
// about the admin pages shows to them. Each launcher admin call decides again.
func (f *Front) admin(w http.ResponseWriter, r *http.Request, user string) {
	yes, err := f.o.Launcher.IsAdmin(r.Context(), user)
	if err != nil {
		f.o.Logger.Error("check administrator", "user", user, "err", err)
		f.fail(w, http.StatusServiceUnavailable, "Atelier couldn't check your access right now. Try again in a moment.")
		return
	}
	if !yes {
		f.fail(w, http.StatusForbidden, "This page is for Atelier's administrators.")
		return
	}
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case r.URL.Path == "/admin" && get:
		http.Redirect(w, r, "/admin/sessions", http.StatusSeeOther)
	case r.URL.Path == "/admin/sessions" && get:
		f.adminSessions(w, r, user)
	case (r.URL.Path == "/admin/suspend" || r.URL.Path == "/admin/terminate") && get:
		f.adminConfirm(w, r, user, strings.TrimPrefix(r.URL.Path, "/admin/"))
	case r.URL.Path == "/admin/suspend" && r.Method == http.MethodPost:
		f.adminDone(w, r, user, "suspend", f.o.Launcher.AdminSuspend(r.Context(), user, r.FormValue("id")))
	case r.URL.Path == "/admin/terminate" && r.Method == http.MethodPost:
		f.adminDone(w, r, user, "terminate", f.o.Launcher.Terminate(r.Context(), user, r.FormValue("id")))
	default:
		http.NotFound(w, r)
	}
}

// isAdmin is whether to show the Administration link; a failed check shows none.
func (f *Front) isAdmin(r *http.Request, user string) bool {
	yes, err := f.o.Launcher.IsAdmin(r.Context(), user)
	return err == nil && yes
}

// adminRow is one session in the overview (ui-spec §6.1).
type adminRow struct {
	ID, Owner, Name, Mark, IDE, Folder string
	StateText, Class, Profile, Limits  string
	Age                                string
	Running, Suspended                 bool
}

func (f *Front) adminSessions(w http.ResponseWriter, r *http.Request, user string) {
	sessions, err := f.o.Launcher.AdminList(r.Context(), user)
	if err != nil {
		f.adminDone(w, r, user, "list", err)
		return
	}
	now := f.now()
	var rows []adminRow
	var running, suspended int
	var reserved int64
	for _, s := range sessions {
		d := f.definition(s.IDE)
		row := adminRow{ID: s.ID, Owner: s.Owner, Name: d.Title, Mark: d.Mark, IDE: d.Title, Profile: "—", Limits: "no limits", Age: span(now.Sub(s.Started))}
		if s.Name != "" {
			row.Name = s.Name
		}
		if s.Folder != "" {
			row.Folder = "~/" + s.Folder
		}
		if s.Profile != "" {
			row.Profile = s.Profile
			row.Limits = sizeText(launcher.Profile{CPUs: s.CPUs, Memory: s.Memory})
		}
		switch {
		case s.Doing != "":
			row.Class = "busy"
			row.StateText = map[string]string{launcher.DoingSuspend: "Suspending…", launcher.DoingResume: "Resuming…"}[s.Doing]
		case s.State == launcher.StateSuspended:
			suspended++
			row.Suspended, row.Class = true, "suspended"
			row.StateText = "Suspended " + span(now.Sub(s.Since)) + suspendedBy[s.SuspendedBy]
		default:
			running++
			reserved += s.Memory
			row.Running, row.Class = true, "running"
			row.StateText = "Running " + span(now.Sub(s.Since))
		}
		rows = append(rows, row)
	}
	summary := fmt.Sprintf("%d running · %d suspended", running, suspended)
	if reserved > 0 {
		summary += fmt.Sprintf(" · %s memory reserved by running sessions", gb(reserved))
	}
	f.render(w, http.StatusOK, adminSessionsPage, map[string]any{
		"User": user, "Admin": true, "Rows": rows, "Summary": summary,
	})
}

// adminConfirm asks before an admin suspend or terminate (ui-spec §6.2), naming the
// session and its owner.
func (f *Front) adminConfirm(w http.ResponseWriter, r *http.Request, user, action string) {
	s, err := f.o.Launcher.AdminGet(r.Context(), user, r.URL.Query().Get("id"))
	if err != nil {
		f.adminDone(w, r, user, action, err)
		return
	}
	if s.Doing != "" || (action == "suspend" && s.State != launcher.StateRunning) {
		http.Redirect(w, r, "/admin/sessions", http.StatusSeeOther)
		return
	}
	name := f.definition(s.IDE).Title
	if s.Name != "" {
		name = s.Name
	}
	f.render(w, http.StatusOK, adminConfirmPage, map[string]any{
		"User": user, "Admin": true, "Action": action, "ID": s.ID, "Name": name, "Owner": s.Owner,
	})
}

// adminDone finishes an admin action: back to the overview, or why not.
func (f *Front) adminDone(w http.ResponseWriter, r *http.Request, user, action string, err error) {
	switch {
	case err == nil:
		http.Redirect(w, r, "/admin/sessions", http.StatusSeeOther)
	case errors.Is(err, launcher.ErrForbidden):
		f.fail(w, http.StatusForbidden, "This page is for Atelier's administrators.")
	case errors.Is(err, launcher.ErrNotFound):
		f.fail(w, http.StatusNotFound, "There is no such session. It may have ended.")
	case errors.Is(err, launcher.ErrBusy):
		f.fail(w, http.StatusConflict, "That session is busy with another action. Try again in a moment.")
	case errors.Is(err, launcher.ErrNotSaved):
		f.fail(w, http.StatusConflict, "The IDE could not save its state, so the session was left running and nothing was lost.")
	default:
		f.o.Logger.Error("admin "+action, "admin", user, "session", r.FormValue("id"), "err", err)
		f.fail(w, http.StatusInternalServerError, "That didn't work. Try again, or check Atelier's log.")
	}
}

// fail renders an error page with a way back.
func (f *Front) fail(w http.ResponseWriter, status int, msg string) {
	f.render(w, status, errorPage, map[string]any{"Message": msg, "Back": "/"})
}

// span is a duration as the admin tables show it: "3 min", "2 h", "5 d".
func span(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "<1 min"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " min"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + " h"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + " d"
}

// gb is bytes as "412 GB" (GiB, as profiles count them), or MB under 1 GiB.
func gb(b int64) string {
	if b < 1<<30 {
		return strconv.FormatInt(b>>20, 10) + " MB"
	}
	return strconv.FormatInt(b>>30, 10) + " GB"
}
