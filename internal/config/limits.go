package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits are the sizes a session can have, who may use each, and how many sessions one
// person may run at once (ADR-0013). Like everything here they are configuration only
// (schema Q1): the admin pages show them read-only.
type Limits struct {
	// Sessions is how many sessions one person may have running at once. Starting
	// and resuming sessions count; suspended ones hold no memory and don't (D2).
	// Default 4.
	Sessions int `json:"sessions,omitempty"`
	// GroupSessions raise Sessions for members of a group; someone in several such
	// groups gets the highest (D7).
	GroupSessions []GroupSessions `json:"groupSessions,omitempty"`
	// Profiles are the sizes a session can be started with, offered smallest first.
	// With none, sessions run without CPU or memory limits (Atelier warns at startup).
	Profiles []Profile `json:"profiles,omitempty"`
	// IdleTimeout is how long a running session must be idle before Atelier suspends
	// it (docs/design/idle.md): a duration like "4h" or "90m", or "never". Default 4h.
	// It applies only to IDEs whose idle detection has been validated.
	IdleTimeout string `json:"idleTimeout,omitempty"`
	// KeepRunningMax is the longest a user can keep one session from being suspended for
	// idling (the session's Keep running option): a duration like "168h", or "never",
	// which doesn't offer the option. Default 168h (7 days). Admin and manual suspends
	// still apply.
	KeepRunningMax string `json:"keepRunningMax,omitempty"`
}

// KeepRunning is KeepRunningMax as a duration; 0 when the option is off. Load has
// already validated it.
func (l Limits) KeepRunning() time.Duration {
	if l.KeepRunningMax == "never" {
		return 0
	}
	d, _ := time.ParseDuration(l.KeepRunningMax)
	return d
}

// Idle is IdleTimeout as a duration; 0 when idle suspension is off. Load has
// already validated it.
func (l Limits) Idle() time.Duration {
	if l.IdleTimeout == "never" {
		return 0
	}
	d, _ := time.ParseDuration(l.IdleTimeout)
	return d
}

// GroupSessions is a higher session cap for one group's members.
type GroupSessions struct {
	Group    string `json:"group" config:"required"`
	Sessions int    `json:"sessions" config:"required"`
}

// Profile is one session size and who may use it.
type Profile struct {
	// Name is the stable identifier stored with each session, e.g. "small".
	Name string `json:"name" config:"required"`
	// Title is what users see, e.g. "Small".
	Title string `json:"title" config:"required"`
	// CPUs is the session's CPU limit, in whole CPUs.
	CPUs int `json:"cpus" config:"required"`
	// Memory is the session's memory limit, e.g. "8GiB" or "512MiB".
	Memory string `json:"memory" config:"required"`
	// Everyone grants the profile to every user who can sign in. Exactly one of
	// Everyone and Groups is given, so a forgotten groups list never grants it to all.
	Everyone bool `json:"everyone,omitempty"`
	// Groups grants it to members of these OS groups (AD groups through SSSD).
	Groups []string `json:"groups,omitempty"`
}

// Defaults and bounds for limits.
const (
	DefaultSessions    = 4
	DefaultIdle        = "4h"
	DefaultKeepRunning = "168h"
	minKeepRunning     = time.Hour
	maxKeepRunning     = 90 * 24 * time.Hour
	minIdle            = 15 * time.Minute // below this a short pause would suspend
	maxIdle            = 30 * 24 * time.Hour
	maxSessions        = 1000
	maxCPUs            = 1024
	minMemory          = 256 << 20 // below this no IDE starts
	maxMemory          = 16 << 40
)

var (
	profileNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	memoryRE      = regexp.MustCompile(`^([1-9][0-9]{0,6})(MiB|GiB|TiB)$`)
)

// MemoryBytes is a Memory value in bytes: a whole number of MiB, GiB or TiB, the units
// Docker and the kernel count in.
func MemoryBytes(s string) (int64, error) {
	m := memoryRE.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("want a whole number of MiB, GiB or TiB, like 8GiB, got %q", s)
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	shift := map[string]uint{"MiB": 20, "GiB": 30, "TiB": 40}[m[2]]
	if n > maxMemory>>shift {
		return 0, fmt.Errorf("%q is more than 16TiB", s)
	}
	return n << shift, nil
}

func (l *Limits) defaults() {
	if l.Sessions == 0 {
		l.Sessions = DefaultSessions
	}
	if l.IdleTimeout == "" {
		l.IdleTimeout = DefaultIdle
	}
	if l.KeepRunningMax == "" {
		l.KeepRunningMax = DefaultKeepRunning
	}
}

// groupName: an OS group name, which for AD may hold spaces ("Domain Users") or a
// domain ("research@corp"), but is one line and has no space at either end.
func groupName(s string) bool {
	return s != "" && s == strings.TrimSpace(s) && utf8.RuneCountInString(s) <= 256 && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (l *Limits) validate(bad func(key, format string, args ...any)) {
	if l.Sessions < 1 || l.Sessions > maxSessions {
		bad("limits.sessions", "want 1-%d, got %d", maxSessions, l.Sessions)
	}
	if l.IdleTimeout != "never" {
		d, err := time.ParseDuration(l.IdleTimeout)
		switch {
		case err != nil:
			bad("limits.idleTimeout", `want a duration like "4h" or "90m", or "never", got %q`, l.IdleTimeout)
		case d < minIdle || d > maxIdle:
			bad("limits.idleTimeout", "want 15m to 720h (30 days), or \"never\", got %s", l.IdleTimeout)
		}
	}
	if l.KeepRunningMax != "never" {
		d, err := time.ParseDuration(l.KeepRunningMax)
		switch {
		case err != nil:
			bad("limits.keepRunningMax", `want a duration like "168h" or "24h", or "never", got %q`, l.KeepRunningMax)
		case d < minKeepRunning || d > maxKeepRunning:
			bad("limits.keepRunningMax", "want 1h to 2160h (90 days), or \"never\", got %s", l.KeepRunningMax)
		}
	}
	seenGroup := map[string]bool{}
	for i, g := range l.GroupSessions {
		key := fmt.Sprintf("limits.groupSessions[%d]", i)
		if !groupName(g.Group) {
			bad(key+".group", "want a group name on one line, got %q", g.Group)
		} else if seenGroup[g.Group] {
			bad(key+".group", "%q is listed twice", g.Group)
		}
		seenGroup[g.Group] = true
		if g.Sessions < 1 || g.Sessions > maxSessions {
			bad(key+".sessions", "want 1-%d, got %d", maxSessions, g.Sessions)
		} else if g.Sessions <= l.Sessions {
			bad(key+".sessions", "%d is not more than limits.sessions (%d); the highest applies, so it would never take effect", g.Sessions, l.Sessions)
		}
	}
	seen := map[string]bool{}
	for i, p := range l.Profiles {
		key := fmt.Sprintf("limits.profiles[%d]", i)
		if !profileNameRE.MatchString(p.Name) {
			bad(key+".name", "want lowercase letters, digits and -, at most 32, got %q", p.Name)
		} else if seen[p.Name] {
			bad(key+".name", "%q is used twice", p.Name)
		}
		seen[p.Name] = true
		if t := p.Title; t == "" || t != strings.TrimSpace(t) || utf8.RuneCountInString(t) > 40 || strings.IndexFunc(t, unicode.IsControl) >= 0 {
			bad(key+".title", "want a short name on one line, at most 40 characters, got %q", t)
		}
		if p.CPUs < 1 || p.CPUs > maxCPUs {
			bad(key+".cpus", "want 1-%d, got %d", maxCPUs, p.CPUs)
		}
		if n, err := MemoryBytes(p.Memory); err != nil {
			bad(key+".memory", "%v", err)
		} else if n < minMemory {
			bad(key+".memory", "%q is less than 256MiB, too little for any IDE", p.Memory)
		}
		switch {
		case p.Everyone && len(p.Groups) > 0:
			bad(key, "give everyone: true or groups, not both")
		case !p.Everyone && len(p.Groups) == 0:
			bad(key, "say who may use it: everyone: true, or groups: [...]")
		}
		for j, g := range p.Groups {
			if !groupName(g) {
				bad(fmt.Sprintf("%s.groups[%d]", key, j), "want a group name on one line, got %q", g)
			}
		}
	}
}
