package web

import (
	"errors"
	"net/http"
	"os/user"
	"strconv"
	"strings"
	"time"

	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/config"
	"github.com/gkroken/Atelier/internal/launcher"
)

// Settings is the loaded configuration the read-only admin pages show (ui-spec §6.3,
// §6.4), and where it came from.
type Settings struct {
	Source        string    // the atelier.yaml path; empty: built-in defaults
	Loaded        time.Time // when it was read
	Limits        config.Limits
	Admin         config.Admin
	RetentionDays int
	// GroupName is a group ID's name; os/user when nil. Tests replace it.
	GroupName func(gid int) (string, error)
}

func (s Settings) groupName(gid int) string {
	if s.GroupName != nil {
		if n, err := s.GroupName(gid); err == nil && n != "" {
			return n
		}
		return strconv.Itoa(gid)
	}
	if g, err := user.LookupGroupId(strconv.Itoa(gid)); err == nil {
		return g.Name
	}
	return strconv.Itoa(gid)
}

// configSource is the line under a config-managed page's title: which file, read when.
func (f *Front) configSource() string {
	s := f.o.Settings
	if s.Source == "" {
		return ""
	}
	out := "From " + s.Source
	if !s.Loaded.IsZero() {
		out += " · loaded " + f.when(s.Loaded)
	}
	return out
}

// accessProfile is one row of the Profiles table.
type accessProfile struct {
	Name, Title, CPUs, Memory string
	Everyone                  bool
	Groups                    []string
	Running                   int
}

// accessGroup is one row of the Group grants table.
type accessGroup struct {
	Group    string
	Everyone bool
	Profiles []string
	Cap      string
}

// accessCheck is the result of looking up a user.
type accessCheck struct {
	Query, Name, Problem string
	Groups               []accessGroupName
	Limited              bool
	Profiles             []profileView
	Cap, CapFrom         string
	Admin                bool
	Running, Suspended   int
}

type accessGroupName struct {
	Name     string
	Relevant bool // named in atelier.yaml: a grant, a cap or the admin group
}

// adminAccess renders /admin/access (ui-spec §6.4): profiles, grants, limits and
// administrators as loaded, all read-only, and a lookup of what one user may use.
func (f *Front) adminAccess(w http.ResponseWriter, r *http.Request, actor string) {
	sessions, err := f.o.Launcher.AdminList(r.Context(), actor)
	if err != nil {
		f.adminDone(w, r, actor, "load", err)
		return
	}
	s := f.o.Settings
	running := map[string]int{}
	for _, se := range sessions {
		if se.State != launcher.StateSuspended {
			running[se.Profile]++
		}
	}
	relevant := map[string]bool{}
	for _, g := range s.Admin.Groups {
		relevant[g] = true
	}
	var profiles []accessProfile
	var groups []accessGroup
	group := func(name string, everyone bool) *accessGroup {
		for i := range groups {
			if groups[i].Group == name && groups[i].Everyone == everyone {
				return &groups[i]
			}
		}
		c := "Default"
		if everyone {
			c = capText(s.Limits.Sessions)
		}
		groups = append(groups, accessGroup{Group: name, Everyone: everyone, Cap: c})
		return &groups[len(groups)-1]
	}
	for _, p := range s.Limits.Profiles {
		row := accessProfile{Name: p.Name, Title: p.Title, CPUs: cpuText(p.CPUs), Memory: p.Memory, Everyone: p.Everyone, Groups: p.Groups, Running: running[p.Name]}
		if b, err := config.MemoryBytes(p.Memory); err == nil {
			row.Memory = memText(b)
		}
		profiles = append(profiles, row)
		if p.Everyone {
			g := group("", true)
			g.Profiles = append(g.Profiles, p.Title)
		}
		for _, name := range p.Groups {
			relevant[name] = true
			g := group(name, false)
			g.Profiles = append(g.Profiles, p.Title)
		}
	}
	for _, gs := range s.Limits.GroupSessions {
		relevant[gs.Group] = true
		group(gs.Group, false).Cap = plural(gs.Sessions, "running session")
	}
	data := map[string]any{
		"User": actor, "Admin": true, "Tab": "access", "Source": f.configSource(),
		"Profiles": profiles, "Groups": groups, "GroupCaps": s.Limits.GroupSessions,
		"DefaultCap": capText(s.Limits.Sessions), "Retention": plural(s.RetentionDays, "day"),
		"Admins": s.Admin.Groups,
	}
	// Which IDEs the idle timer suspends: only those whose detection is validated.
	if d := s.Limits.Idle(); d > 0 {
		var on, off []string
		for _, name := range f.o.IDEs() {
			if def, err := f.o.LookupIDE(name); err == nil && def.IdleSuspend {
				on = append(on, def.Title)
			} else if err == nil {
				off = append(off, def.Title)
			}
		}
		data["IdleRule"], data["IdleOn"], data["IdleOff"] = idleText(d), on, off
	}
	if q := strings.TrimSpace(r.URL.Query().Get("user")); q != "" {
		data["Check"] = f.checkUser(r, actor, q, relevant)
	}
	f.render(w, http.StatusOK, adminAccessPage, data)
}

// checkUser looks q up as sign-in does, then asks the launcher what it enforces for
// that account: the same Grant as at every start (ui-spec §6.4, acceptance 3).
func (f *Front) checkUser(r *http.Request, actor, q string, relevant map[string]bool) accessCheck {
	c := accessCheck{Query: q}
	acct, err := f.o.Accounts(q)
	switch {
	case errors.Is(err, account.ErrNoAccount):
		c.Problem = "No account named " + q + " on this server."
		return c
	case errors.Is(err, account.ErrRefused):
		c.Problem = q + " can't use Atelier: the account is refused (system accounts and root can't sign in)."
		return c
	case err != nil:
		f.o.Logger.Error("access page: look up account", "query", q, "err", err)
		c.Problem = "Atelier couldn't look up " + q + " right now. Try again in a moment."
		return c
	}
	check, err := f.o.Launcher.AdminCheckUser(r.Context(), actor, acct.Name)
	if err != nil {
		f.o.Logger.Error("access page: check user", "user", acct.Name, "err", err)
		c.Problem = "Atelier couldn't work out what " + acct.Name + " may use right now. Try again in a moment."
		return c
	}
	c.Name, c.Admin, c.Running, c.Suspended = acct.Name, check.Admin, check.Running, check.Suspended
	seen := map[int]bool{}
	for _, gid := range append([]int{acct.GID}, acct.Groups...) {
		if seen[gid] {
			continue
		}
		seen[gid] = true
		n := f.o.Settings.groupName(gid)
		c.Groups = append(c.Groups, accessGroupName{Name: n, Relevant: relevant[n]})
	}
	g := check.Grant
	c.Limited = g.Limited
	for _, p := range g.Profiles {
		c.Profiles = append(c.Profiles, profileView{Name: p.Name, Title: p.Title, Spec: sizeText(p)})
	}
	c.Cap, c.CapFrom = capText(g.Cap), "the default"
	if g.CapGroup != "" {
		c.CapFrom = "group " + g.CapGroup
	}
	return c
}

// capText is a session cap in words.
func capText(n int) string {
	if n == 0 {
		return "No limit"
	}
	return plural(n, "running session")
}
