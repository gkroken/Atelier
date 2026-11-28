package launcher

import (
	"context"
	"errors"
	"fmt"
)

// Profile is a session size (ADR-0013): its CPU and memory limits.
type Profile struct {
	Name, Title string
	CPUs        int
	Memory      int64 // bytes
}

// Grant is what one user may start now.
type Grant struct {
	// Limited: profiles are configured, so every session needs one of Profiles. When
	// false, sessions run without limits and Profiles is empty.
	Limited bool
	// Profiles are those granted to the user, smallest first. Limited and empty: the
	// user may start nothing.
	Profiles []Profile
	// Cap is how many sessions the user may have running at once (starting and
	// resuming count; suspended don't, D2). 0: no cap.
	Cap int
	// CapGroup is the group whose higher cap applies (D7, the highest wins); empty:
	// the default cap. For the access page's lookup (ui-spec §6.4).
	CapGroup string
	// More: some configured profile isn't granted to the user, so the New Session
	// page can say larger ones exist (without naming them).
	More bool
}

// Policy decides a user's Grant: internal/limits, from atelier.yaml. It resolves the
// account's groups from the OS each time, so a change in AD applies at the next start.
type Policy interface {
	// Admin says whether user is an administrator now (D3). An error means it can't
	// be told, and is never taken as a yes.
	Admin(ctx context.Context, user string) (bool, error)
	Grant(ctx context.Context, user string) (Grant, error)
}

// ErrAtCap: the user already has as many sessions running as their cap allows.
var ErrAtCap = errors.New("at the session limit")

// AtCapError is ErrAtCap with the cap, for the message.
type AtCapError struct{ Cap int }

func (e AtCapError) Error() string {
	return fmt.Sprintf("at the limit of %d running sessions", e.Cap)
}
func (e AtCapError) Is(target error) bool { return target == ErrAtCap }

// ErrProfile: the profile asked for isn't granted to the user, or they have none.
var ErrProfile = errors.New("that session size isn't available to you")

// Grant is user's Grant: what they may start now. Without a Policy, no limits.
func (l *Launcher) Grant(ctx context.Context, user string) (Grant, error) {
	if l.opts.Policy == nil {
		return Grant{}, nil
	}
	g, err := l.opts.Policy.Grant(ctx, user)
	if err != nil {
		return Grant{}, fmt.Errorf("check what %s may start: %w", user, err)
	}
	return g, nil
}

// pick is the profile named in g, or the smallest when name is empty.
func pick(g Grant, name string) (Profile, error) {
	if !g.Limited {
		if name != "" {
			return Profile{}, ErrProfile
		}
		return Profile{}, nil
	}
	if len(g.Profiles) == 0 {
		return Profile{}, ErrProfile
	}
	if name == "" {
		return g.Profiles[0], nil
	}
	for _, p := range g.Profiles {
		if p.Name == name {
			return p, nil
		}
	}
	return Profile{}, ErrProfile
}

// unreserveLocked gives back a place Start held under the cap. l.mu held.
func (l *Launcher) unreserveLocked(user string) {
	if l.starting[user] <= 1 {
		delete(l.starting, user)
		return
	}
	l.starting[user]--
}

// activeLocked counts user's sessions against their cap: running ones (suspending
// still counts until it is done), resuming ones, and starts not yet listed. l.mu held.
func (l *Launcher) activeLocked(user string) int {
	n := l.starting[user]
	for _, s := range l.sessions {
		if s.Owner == user && (s.State == StateRunning || s.Doing == DoingResume) {
			n++
		}
	}
	return n
}
