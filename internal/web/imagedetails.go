package web

import (
	"net/http"
	"strings"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/launcher"
)

// adminImage renders /admin/images/<name> (ui-spec §6.3, image details): the
// catalogue's fields in full (the configuration entry, the whole error and digest),
// its size on the host and build date, the sessions using it, and its pull history.
func (f *Front) adminImage(w http.ResponseWriter, r *http.Request, actor, name string) {
	im, err := f.o.Launcher.AdminImage(r.Context(), actor, name)
	if err != nil {
		f.imageDone(w, r, actor, err)
		return
	}
	sessions, err := f.o.Launcher.AdminList(r.Context(), actor)
	if err != nil {
		f.imageDone(w, r, actor, err)
		return
	}
	now := f.now()
	var using []adminRow
	for _, s := range sessions {
		if s.Image == im.Reference {
			using = append(using, f.adminRowFor(s, now))
		}
	}
	inUse, _ := imageUse([]launcher.Image{im}, sessions)
	data := map[string]any{
		"User": actor, "Admin": true, "Tab": "images", "I": f.imageRowFor(im, inUse(im.Reference)),
		"Sessions": using, "Refresh": im.State == launcher.ImagePulling,
	}
	evs, err := f.o.Launcher.AdminImageHistory(r.Context(), actor, name)
	if err != nil {
		f.o.Logger.Error("admin: image history", "image", name, "err", err)
		data["HistoryErr"] = true
	}
	var history []timelineEntry
	for _, ev := range evs {
		e := imageHistoryText(ev, im.Reference)
		e.When = f.when(ev.At)
		history = append(history, e)
	}
	data["History"] = history
	f.render(w, http.StatusOK, adminImagePage, data)
}

// imageHistoryText is a catalogue event as a sentence, naming the reference when it
// isn't the one atelier.yaml gives now (the image was republished under a new one).
func imageHistoryText(ev audit.Event, ref string) timelineEntry {
	d := ev.Detail
	var e timelineEntry
	switch ev.Kind {
	case audit.ImagePullStart:
		e.Text = "Pull started"
		switch d["why"] {
		case "published":
			e.Text += " (published)"
		case "retry":
			e.Text += " (retry)"
		}
	case audit.ImageReady:
		e.Text = "Ready"
		if dg := d["digest"]; dg != "" {
			e.Detail = dg
		}
	case audit.ImagePullFailed:
		e.Text, e.Detail, e.Problem = "Pull failed", d["error"], true
	case audit.ImageMissing:
		e.Text, e.Problem = "No longer on the server", true
	case audit.ImagePullRetry:
		e.Text = "Retry asked for"
		if ev.Actor != "" {
			e.Text += " by " + ev.Actor
		}
	default:
		e.Text = ev.Kind
	}
	if r := d["reference"]; r != "" && r != ref {
		e.Text += ", as " + r
	}
	return e
}

// imageBack is where a Retry pull returns to: the image's details page when it was
// asked for there, else the catalogue. name is only used once the retry succeeded,
// so it is a name the catalogue has (lowercase letters, digits and hyphens).
func imageBack(r *http.Request) string {
	if name := r.FormValue("name"); r.FormValue("back") == "details" && !strings.ContainsAny(name, "/?#%\\") {
		return "/admin/images/" + name
	}
	return "/admin/images"
}
