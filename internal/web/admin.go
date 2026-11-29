package web

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gkroken/Atelier/internal/ide"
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
	case strings.HasPrefix(r.URL.Path, "/admin/sessions/") && strings.HasSuffix(r.URL.Path, "/output") && get:
		f.adminOutput(w, r, user, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/admin/sessions/"), "/output"))
	case strings.HasPrefix(r.URL.Path, "/admin/sessions/") && get:
		f.adminSession(w, r, user, strings.TrimPrefix(r.URL.Path, "/admin/sessions/"))
	case r.URL.Path == "/admin/access" && get:
		f.adminAccess(w, r, user)
	case r.URL.Path == "/admin/images" && get:
		f.adminImages(w, r, user)
	case r.URL.Path == "/admin/images/retry" && r.Method == http.MethodPost:
		f.imageDone(w, r, user, f.o.Launcher.RetryImage(r.Context(), user, r.FormValue("name")))
	case strings.HasPrefix(r.URL.Path, "/admin/images/") && get:
		f.adminImage(w, r, user, strings.TrimPrefix(r.URL.Path, "/admin/images/"))
	case (r.URL.Path == "/admin/suspend" || r.URL.Path == "/admin/terminate") && get:
		f.adminConfirm(w, r, user, strings.TrimPrefix(r.URL.Path, "/admin/"))
	case r.URL.Path == "/admin/suspend" && r.Method == http.MethodPost:
		f.adminDone(w, r, user, "suspend", f.o.Launcher.AdminSuspend(r.Context(), user, r.FormValue("id")))
	case r.URL.Path == "/admin/terminate" && r.Method == http.MethodPost:
		f.adminDone(w, r, user, "terminate", f.o.Launcher.Terminate(r.Context(), user, r.FormValue("id"), r.FormValue("message")))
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
	ID, Owner, Name, Mark, Tint, IDE  string
	Folder                            string
	StateText, Class, Profile, Limits string
	Age                               string
	Running, Suspended                bool
}

// adminSuspendedBy is the end of a suspended session's state on the admin pages:
// "by you" on the owner's dashboard would read as the admin there.
var adminSuspendedBy = map[string]string{
	launcher.SuspendedByUser:        " by the owner",
	launcher.SuspendedByIdle:        " after being idle",
	launcher.SuspendedByIdleProgram: " after a long time unused, with a program still running (stopped)",
	launcher.SuspendedByAdmin:       " by an administrator",
}

// adminRowFor is session s as the admin pages show it.
func (f *Front) adminRowFor(s launcher.Session, now time.Time) adminRow {
	d := f.definition(s.IDE)
	row := adminRow{ID: s.ID, Owner: s.Owner, Name: d.Title, Mark: d.Mark, Tint: d.Tint, IDE: d.Title, Profile: "—", Limits: "no limits", Age: span(now.Sub(s.Started))}
	if s.Name != "" {
		row.Name = s.Name
	}
	if s.Folder != "" {
		row.Folder = "~/" + s.Folder
	}
	if s.Profile != "" {
		row.Profile = profileTitle(f.o.Settings.Limits, s.Profile)
		row.Limits = sizeText(launcher.Profile{CPUs: s.CPUs, Memory: s.Memory})
	}
	switch {
	case s.Doing != "":
		row.Class = "busy"
		row.StateText = map[string]string{launcher.DoingSuspend: "Suspending…", launcher.DoingResume: "Resuming…"}[s.Doing]
	case s.State == launcher.StateSuspended:
		row.Suspended, row.Class = true, "suspended"
		row.StateText = "Suspended " + span(now.Sub(s.Since)) + adminSuspendedBy[s.SuspendedBy]
	default:
		row.Running, row.Class = true, "running"
		row.StateText = "Running " + span(now.Sub(s.Since))
	}
	return row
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
		row := f.adminRowFor(s, now)
		switch {
		case row.Suspended:
			suspended++
		case row.Running:
			running++
			reserved += s.Memory
		}
		rows = append(rows, row)
	}
	summary := fmt.Sprintf("%d running · %d suspended", running, suspended)
	if reserved > 0 {
		summary += fmt.Sprintf(" · %s memory reserved by running sessions", gb(reserved))
	}
	f.render(w, http.StatusOK, adminSessionsPage, map[string]any{
		"User": user, "Admin": true, "Tab": "sessions", "Rows": rows, "Summary": summary,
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
		"User": user, "Admin": true, "Tab": "sessions", "Action": action, "ID": s.ID, "Name": name, "Owner": s.Owner,
		"MaxMessage": launcher.MaxMessage,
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

// imageRow is one image in the catalogue page (ui-spec §6.3).
type imageRow struct {
	Name, Title, Description, Reference string
	IDEs                                []ide.Definition
	State, Class, Detail, Error         string
	Pulled, Digest, InUse               string
	DigestFull, Size, Built             string
	Retry                               bool
}

// imageRowFor is one image as the catalogue and its details page show it.
func (f *Front) imageRowFor(im launcher.Image, inUse string) imageRow {
	now := f.now()
	row := imageRow{Name: im.Name, Title: im.Title, Description: im.Description, Reference: im.Reference,
		InUse: inUse, Retry: im.Retryable(), Pulled: "—"}
	for _, n := range im.IDEs {
		row.IDEs = append(row.IDEs, f.definition(n))
	}
	switch im.State {
	case launcher.ImageReady:
		row.State, row.Class = "✓ Ready", "running"
	case launcher.ImagePulling:
		row.Class = "busy"
		row.State = "⟳ Waiting to pull"
		if !im.Since.IsZero() {
			row.State = "⟳ Pulling (started " + span(now.Sub(im.Since)) + " ago)"
		}
		row.Detail = "Users will see this image when it's ready."
	case launcher.ImageFailed:
		row.State, row.Class, row.Error = "⚠ Pull failed", "problem", im.Error
		row.Detail = "Check the reference in atelier.yaml, or retry if the registry was unavailable."
	case launcher.ImageMissing:
		row.State, row.Class = "⚠ Missing from host", "problem"
		row.Detail = "This image was ready but is no longer on the server. Suspended sessions using it can't resume. Retry the pull to restore it."
	}
	switch {
	case !im.Pulled.IsZero():
		row.Pulled = f.when(im.Pulled)
	case im.State == launcher.ImageReady:
		row.Pulled = "Already on the server"
	}
	if im.State == launcher.ImageReady {
		if d := strings.TrimPrefix(im.Digest, "sha256:"); d != "" {
			row.Digest, row.DigestFull = "sha256:"+d[:min(12, len(d))]+"…", im.Digest
		}
		if im.Size > 0 {
			row.Size = bytesText(im.Size)
		}
		if !im.Built.IsZero() {
			row.Built = f.when(im.Built)
		}
	}
	return row
}

// retiredRow is an image no longer in the catalogue that sessions still use.
type retiredRow struct{ Reference, InUse string }

// adminImages shows whether each configured image is ready for users (ui-spec §6.3).
// Read-only but for Retry pull on a failed or missing image (D5).
func (f *Front) adminImages(w http.ResponseWriter, r *http.Request, user string) {
	images, builtIn, err := f.o.Launcher.AdminImages(r.Context(), user)
	if err != nil {
		f.imageDone(w, r, user, err)
		return
	}
	sessions, err := f.o.Launcher.AdminList(r.Context(), user)
	if err != nil {
		f.imageDone(w, r, user, err)
		return
	}
	inUse, retired := imageUse(images, sessions)
	var rows []imageRow
	pulling := false
	for _, im := range images {
		row := f.imageRowFor(im, inUse(im.Reference))
		pulling = pulling || im.State == launcher.ImagePulling
		rows = append(rows, row)
	}
	f.render(w, http.StatusOK, adminImagesPage, map[string]any{
		"User": user, "Admin": true, "Tab": "images", "Rows": rows, "Retired": retired,
		"BuiltIn": builtIn, "Refresh": pulling, "Source": f.configSource(),
	})
}

// imageUse says how many sessions use each image reference ("2 running · 1
// suspended", or "—"), and lists the references sessions use that the catalogue no
// longer has: retired, still in use (ui-spec §6.3).
func imageUse(images []launcher.Image, sessions []launcher.Session) (func(ref string) string, []retiredRow) {
	type count struct{ running, suspended int }
	use := map[string]*count{}
	for _, s := range sessions {
		c := use[s.Image]
		if c == nil {
			c = &count{}
			use[s.Image] = c
		}
		if s.State == launcher.StateSuspended {
			c.suspended++
		} else {
			c.running++
		}
	}
	inUse := func(ref string) string {
		c := use[ref]
		if c == nil {
			return "—"
		}
		return fmt.Sprintf("%d running · %d suspended", c.running, c.suspended)
	}
	configured := map[string]bool{}
	for _, im := range images {
		configured[im.Reference] = true
	}
	var retired []retiredRow
	for ref := range use {
		if ref != "" && !configured[ref] {
			retired = append(retired, retiredRow{Reference: ref, InUse: inUse(ref)})
		}
	}
	sort.Slice(retired, func(i, j int) bool { return retired[i].Reference < retired[j].Reference })
	return inUse, retired
}

// imageDone finishes a retry: back to the images, or why not.
func (f *Front) imageDone(w http.ResponseWriter, r *http.Request, user string, err error) {
	switch {
	case err == nil:
		http.Redirect(w, r, imageBack(r), http.StatusSeeOther)
	case errors.Is(err, launcher.ErrForbidden):
		f.fail(w, http.StatusForbidden, "This page is for Atelier's administrators.")
	case errors.Is(err, launcher.ErrNotFound):
		f.fail(w, http.StatusNotFound, "There is no such image in the configuration.")
	case errors.Is(err, launcher.ErrNotRetryable):
		f.fail(w, http.StatusConflict, "That image's pull didn't fail and it isn't missing, so there is nothing to retry.")
	default:
		f.o.Logger.Error("admin images", "admin", user, "image", r.FormValue("name"), "err", err)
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

// adminOutput renders /admin/sessions/<id>/output: the session's last lines of output,
// when admin.showSessionOutput is on (404 otherwise, as if the page weren't there).
func (f *Front) adminOutput(w http.ResponseWriter, r *http.Request, user, id string) {
	if !f.o.Launcher.OutputEnabled() {
		http.NotFound(w, r)
		return
	}
	s, err := f.o.Launcher.AdminGet(r.Context(), user, id)
	if err != nil {
		f.adminDone(w, r, user, "show output of", err)
		return
	}
	lines, err := f.o.Launcher.AdminOutput(r.Context(), user, id)
	if err != nil {
		f.adminDone(w, r, user, "show output of", err)
		return
	}
	name := f.definition(s.IDE).Title
	if s.Name != "" {
		name = s.Name
	}
	f.render(w, http.StatusOK, adminOutputPage, map[string]any{"User": user, "Admin": true, "Tab": "sessions",
		"ID": s.ID, "Name": name, "Owner": s.Owner, "Lines": launcher.OutputLines, "Text": lines})
}
