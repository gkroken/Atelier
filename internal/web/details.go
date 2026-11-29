package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/config"
	"github.com/gkroken/Atelier/internal/launcher"
)

// timelineEntry is one line of a session's timeline (ui-spec §6.2).
type timelineEntry struct {
	When, Text, Detail string
	Problem            bool
}

// detailsView is the session details page's overview.
type detailsView struct {
	adminRow
	UID                   int
	ImageTitle, Reference string
	ImageID, ImageIDShort string
	Created, Since        string
	ProfileNote           string
	ShortID, ContainerID  string
	Timeline              []timelineEntry
	TimelineErr           bool
	IdleRule, IdleAt      string // "Suspends after 4 h idle", and the time it would
	CPUUse, MemoryUse     string // "0.42 of 2 cores", "1.2 GB of 4 GB"; empty: not read yet
	CPUSpan               string // "last 5 min", what CPUUse averages over
}

// adminSession renders /admin/sessions/<id> (ui-spec §6.2): one session, its timeline
// and the actions open to it now. Nothing on it opens the IDE or links to the
// session's URL (acceptance 3).
func (f *Front) adminSession(w http.ResponseWriter, r *http.Request, actor, id string) {
	s, err := f.o.Launcher.AdminGet(r.Context(), actor, id)
	if err != nil {
		f.adminDone(w, r, actor, "show", err)
		return
	}
	now := f.now()
	v := detailsView{
		adminRow: f.adminRowFor(s, now), UID: s.UID, Reference: s.Image, ImageID: s.ImageID,
		Created: f.when(s.Started), Since: f.when(s.Since), ShortID: s.ID[:min(8, len(s.ID))], ContainerID: s.ContainerID,
	}
	if d := strings.TrimPrefix(s.ImageID, "sha256:"); d != "" {
		v.ImageIDShort = "sha256:" + d[:min(12, len(d))] + "…"
	}
	v.ImageTitle = f.imageTitle(r, actor, s.Image)
	v.ProfileNote = profileNote(f.o.Settings.Limits, s)
	if v.IdleRule = idleText(f.o.Launcher.IdleAfter(s)); v.IdleRule != "" && s.KeepUntil.After(now) {
		v.IdleRule = "Kept running by " + s.Owner + " until " + f.when(s.KeepUntil) + "; then s" + strings.TrimPrefix(v.IdleRule, "S")
	}
	if v.IdleRule != "" {
		if at, ok := f.o.Launcher.IdleAt(s.ID); ok {
			v.IdleAt = f.when(at)
		}
	}
	if u, ok := f.o.Launcher.UsageOf(s.ID); ok && s.State == launcher.StateRunning {
		v.CPUUse, v.CPUSpan, v.MemoryUse = usageText(u, s.CPUs, s.Memory)
	}
	evs, err := f.o.Launcher.AdminTimeline(r.Context(), actor, id)
	if err != nil {
		f.o.Logger.Error("admin: session timeline", "session", id, "err", err)
		v.TimelineErr = true
	}
	for _, ev := range evs {
		e := timelineText(ev)
		e.When = f.when(ev.At)
		v.Timeline = append(v.Timeline, e)
	}
	f.render(w, http.StatusOK, adminSessionPage, map[string]any{"User": actor, "Admin": true, "Tab": "sessions", "S": v,
		"Output": f.o.Launcher.OutputEnabled(), "OutputLines": launcher.OutputLines})
}

// imageTitle is the catalogue's display name for a reference; empty if the catalogue
// has none (built-in images, or retired).
func (f *Front) imageTitle(r *http.Request, actor, ref string) string {
	images, _, err := f.o.Launcher.AdminImages(r.Context(), actor)
	if err != nil {
		return ""
	}
	for _, im := range images {
		if im.Reference == ref {
			return im.Title
		}
	}
	return ""
}

// profileNote flags a profile changed in atelier.yaml since the session started
// (acceptance 4): the session keeps the limits it started with.
// profileTitle is the title atelier.yaml gives profile name, as the user saw it when
// starting; the name itself if the profile is gone or has no title.
func profileTitle(lim config.Limits, name string) string {
	for _, p := range lim.Profiles {
		if p.Name == name && p.Title != "" {
			return p.Title
		}
	}
	return name
}

func profileNote(lim config.Limits, s launcher.Session) string {
	if s.Profile == "" {
		return ""
	}
	for _, p := range lim.Profiles {
		if p.Name != s.Profile {
			continue
		}
		mem, err := config.MemoryBytes(p.Memory)
		if err != nil || (p.CPUs == s.CPUs && mem == s.Memory) {
			return ""
		}
		return "Profile has changed since this session started (now " + sizeText(launcher.Profile{CPUs: p.CPUs, Memory: mem}) + ")."
	}
	return "This profile is no longer in atelier.yaml."
}

// timelineText is an event as a sentence for the timeline, with a detail line where one
// helps. Kinds it doesn't know show as they are stored.
func timelineText(ev audit.Event) timelineEntry {
	by := func(who string) string {
		if who == "" {
			return ""
		}
		return " by " + who
	}
	d := ev.Detail
	switch ev.Kind {
	case audit.SessionStart:
		e := timelineEntry{Text: "Started" + by(ev.Account)}
		if d["image"] != "" {
			e.Detail = d["image"]
		}
		return e
	case audit.SessionStartFailed:
		return timelineEntry{Text: "Start failed", Detail: d["error"], Problem: true}
	case audit.SessionSuspend:
		switch d["by"] {
		case "idle":
			return timelineEntry{Text: "Suspended after being idle"}
		case "idle-program":
			// The cap: a program was still running, but nobody had used the session.
			e := timelineEntry{Text: "Suspended after a long time unused; a program left running in it was stopped"}
			if u, err := time.ParseDuration(d["unused"]); err == nil {
				e.Text = "Suspended after " + span(u) + " unused; a program left running in it was stopped"
			}
			return e
		case "admin":
			return timelineEntry{Text: "Suspended" + by(ev.Actor) + " (administrator)"}
		}
		return timelineEntry{Text: "Suspended" + by(ev.Account)}
	case audit.SessionResume:
		return timelineEntry{Text: "Resumed" + by(ev.Account)}
	case audit.SessionQuit:
		if d["finished_at_startup"] == "true" {
			return timelineEntry{Text: "Quit, finished when Atelier started"}
		}
		return timelineEntry{Text: "Quit" + by(ev.Account)}
	case audit.SessionTerminate:
		e := timelineEntry{Text: "Terminated" + by(ev.Actor) + " (administrator)", Problem: true}
		if m := d["message"]; m != "" {
			e.Detail = "Message to " + ev.Account + ": “" + m + "”"
		}
		return e
	case audit.SessionOutputViewed:
		return timelineEntry{Text: "Output viewed" + by(ev.Actor)}
	case audit.SessionKeepRunning:
		if d["until"] == "off" {
			return timelineEntry{Text: "Keep running turned off" + by(ev.Account)}
		}
		e := timelineEntry{Text: "Kept running" + by(ev.Account)}
		if t, err := time.Parse(time.RFC3339, d["until"]); err == nil {
			e.Text = "Kept running until " + t.Local().Format("2 Jan, 15:04") + by(ev.Account)
		}
		return e
	case audit.SessionAdopted:
		return timelineEntry{Text: "Listed again after Atelier restarted"}
	case audit.SessionEnded:
		return timelineEntry{Text: "Ended when Atelier started", Detail: d["reason"], Problem: true}
	case audit.ContainerRemoved:
		return timelineEntry{Text: "Container removed", Detail: d["why"]}
	}
	return timelineEntry{Text: ev.Kind}
}

// usageText puts a session's usage in words, against its limits (0: none): CPU in
// cores, with the span it averages over ("" until there are two readings), and memory.
func usageText(u launcher.Usage, cpus int, mem int64) (cpu, span, memory string) {
	if u.Span > 0 {
		c := u.Cores
		if c < 0 {
			c = 0
		}
		cpu = strconv.FormatFloat(c, 'f', 2, 64)
		if cpus > 0 {
			cpu += " of " + strconv.Itoa(cpus)
		}
		if cpus == 1 {
			cpu += " core"
		} else {
			cpu += " cores"
		}
		span = "last " + durText(u.Span.Round(time.Minute))
	}
	memory = bytesText(u.Memory)
	if mem > 0 {
		memory += " of " + memText(mem)
	}
	return cpu, span, memory
}

// bytesText is an amount of memory in use: GB with one decimal from 1 GB, else MB.
func bytesText(b int64) string {
	if b >= 1<<30 {
		return strconv.FormatFloat(float64(b)/(1<<30), 'f', 1, 64) + " GB"
	}
	return strconv.FormatInt(b>>20, 10) + " MB"
}
