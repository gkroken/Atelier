// Package limits decides what each user may start, from atelier.yaml's limits section
// (ADR-0013): the profiles granted to them, smallest first, and their session cap. It
// is the launcher's Policy; the launcher enforces what it decides.
//
// Group membership comes from the OS at every decision (account.Resolve, so through
// SSSD for AD), so a change in AD applies at the next start, not the next sign-in. A
// configured group the OS says doesn't exist is a group nobody is in: it grants
// nothing. A lookup that fails for another reason (SSSD unreachable) fails the whole
// decision, so the user is told to try again rather than given less than they have
// (atelier-1e50f6c-N1).
package limits

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/user"
	"slices"
	"strconv"

	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/config"
	"github.com/gkroken/Atelier/internal/launcher"
)

// Policy implements launcher.Policy.
type Policy struct {
	cfg      config.Limits
	profiles []launcher.Profile // cfg.Profiles converted, in config order
	resolve  func(name string) (account.Account, error)
	// group is a group name's ID; user.LookupGroup in production.
	group func(name string) (int, error)
	log   *slog.Logger
}

var _ launcher.Policy = (*Policy)(nil)

// New returns the policy for cfg (already validated by config.Load), resolving
// accounts with resolve.
func New(cfg config.Limits, resolve func(name string) (account.Account, error), log *slog.Logger) (*Policy, error) {
	p := &Policy{cfg: cfg, resolve: resolve, group: lookupGroup, log: log}
	for _, c := range cfg.Profiles {
		mem, err := config.MemoryBytes(c.Memory)
		if err != nil {
			return nil, fmt.Errorf("limits: profile %s: %w", c.Name, err)
		}
		p.profiles = append(p.profiles, launcher.Profile{Name: c.Name, Title: c.Title, CPUs: c.CPUs, Memory: mem})
	}
	return p, nil
}

func lookupGroup(name string) (int, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

// Grant implements launcher.Policy.
func (p *Policy) Grant(_ context.Context, name string) (launcher.Grant, error) {
	acct, err := p.resolve(name)
	if err != nil {
		return launcher.Grant{}, err
	}
	member := map[int]bool{acct.GID: true}
	for _, g := range acct.Groups {
		member[g] = true
	}
	var lookupErr error
	in := func(group string) bool {
		gid, err := p.group(group)
		var unknown user.UnknownGroupError
		switch {
		case errors.As(err, &unknown):
			p.log.Warn("limits: group not found; it grants nothing", "group", group)
			return false
		case err != nil:
			lookupErr = cmp.Or(lookupErr, fmt.Errorf("look up group %q: %w", group, err))
			return false
		}
		return member[gid]
	}
	g := launcher.Grant{Limited: len(p.profiles) > 0, Cap: p.cfg.Sessions}
	for _, gs := range p.cfg.GroupSessions {
		if gs.Sessions > g.Cap && in(gs.Group) {
			g.Cap = gs.Sessions
		}
	}
	for i, c := range p.cfg.Profiles {
		if c.Everyone || slices.ContainsFunc(c.Groups, in) {
			g.Profiles = append(g.Profiles, p.profiles[i])
		} else {
			g.More = true
		}
	}
	if lookupErr != nil {
		return launcher.Grant{}, lookupErr
	}
	// Smallest first: by memory, then CPUs, then config order (stable).
	slices.SortStableFunc(g.Profiles, func(a, b launcher.Profile) int {
		return cmp.Or(cmp.Compare(a.Memory, b.Memory), cmp.Compare(a.CPUs, b.CPUs))
	})
	return g, nil
}
