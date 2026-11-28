package launcher

import (
	"context"
	"errors"
	"fmt"
	"sort"
)

// ErrForbidden: the caller isn't an administrator. The admin pages answer 403.
var ErrForbidden = errors.New("administrators only")

// IsAdmin says whether user is an administrator now (D3): membership of an admin
// group, from the OS at every call. Without a Policy nobody is. Every admin action
// below asks this itself; a page asking first only decides what to show.
func (l *Launcher) IsAdmin(ctx context.Context, user string) (bool, error) {
	if l.opts.Policy == nil || user == "" {
		return false, nil
	}
	yes, err := l.opts.Policy.Admin(ctx, user)
	if err != nil {
		return false, fmt.Errorf("check whether %s is an administrator: %w", user, err)
	}
	return yes, nil
}

// authorize returns nil only for an administrator: ErrForbidden for anyone else, and
// the lookup's error when it can't be told (never taken as a yes).
func (l *Launcher) authorize(ctx context.Context, actor string) error {
	yes, err := l.IsAdmin(ctx, actor)
	if err != nil {
		return err
	}
	if !yes {
		return ErrForbidden
	}
	return nil
}

// AdminList returns every listed session of every user, newest first, for an
// administrator.
func (l *Launcher) AdminList(ctx context.Context, actor string) ([]Session, error) {
	if err := l.authorize(ctx, actor); err != nil {
		return nil, err
	}
	l.mu.Lock()
	out := make([]Session, 0, len(l.sessions))
	for _, s := range l.sessions {
		out = append(out, *s)
	}
	l.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Started.After(out[j].Started) })
	return out, nil
}

// AdminGet returns one session, whoever owns it, for an administrator.
func (l *Launcher) AdminGet(ctx context.Context, actor, id string) (Session, error) {
	if err := l.authorize(ctx, actor); err != nil {
		return Session{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.sessions[id]
	if !ok {
		return Session{}, ErrNotFound
	}
	return *s, nil
}

// AdminSuspend suspends any running session for an administrator, as the owner's
// Suspend does: the save step first, and a failed save leaves it running (ErrNotSaved).
// The row then says "by an administrator", and the event names the admin.
func (l *Launcher) AdminSuspend(ctx context.Context, actor, id string) error {
	s, err := l.AdminGet(ctx, actor, id)
	if err != nil {
		return err
	}
	return l.suspend(ctx, s.Owner, id, SuspendedByAdmin, actor)
}

// Terminate ends any running or suspended session for an administrator, as the owner's
// Quit does, recorded as ended by an admin with the admin as actor. Nothing in Atelier
// lets an admin open, resume or start a user's session.
func (l *Launcher) Terminate(ctx context.Context, actor, id string) error {
	s, err := l.AdminGet(ctx, actor, id)
	if err != nil {
		return err
	}
	return l.quit(ctx, s.Owner, id, EndAdmin, actor)
}

// AdminImages returns the image catalogue with each image's state, for an
// administrator. Without a catalogue, none.
func (l *Launcher) AdminImages(ctx context.Context, actor string) (images []Image, builtIn bool, err error) {
	if err := l.authorize(ctx, actor); err != nil {
		return nil, false, err
	}
	if l.opts.Images == nil {
		return nil, false, nil
	}
	return l.opts.Images.List(), l.opts.Images.BuiltIn(), nil
}

// UserCheck is what the access page's lookup shows for one user (ui-spec §6.4): what
// the launcher enforces for them, from the same Grant it checks at every start.
type UserCheck struct {
	Grant              Grant
	Admin              bool
	Running, Suspended int
}

// AdminCheckUser is what user may start and has now, for an administrator. user is a
// canonical account name (resolved by the caller, as at sign-in).
func (l *Launcher) AdminCheckUser(ctx context.Context, actor, user string) (UserCheck, error) {
	if err := l.authorize(ctx, actor); err != nil {
		return UserCheck{}, err
	}
	g, err := l.Grant(ctx, user)
	if err != nil {
		return UserCheck{}, err
	}
	admin, err := l.IsAdmin(ctx, user)
	if err != nil {
		return UserCheck{}, err
	}
	c := UserCheck{Grant: g, Admin: admin}
	for _, s := range l.List(user) {
		if s.State == StateSuspended && s.Doing != DoingResume {
			c.Suspended++
		} else {
			c.Running++
		}
	}
	return c, nil
}

// RetryImage pulls a failed or missing image again, for an administrator (D5). It
// changes no configuration; the event names the admin.
func (l *Launcher) RetryImage(ctx context.Context, actor, name string) error {
	if err := l.authorize(ctx, actor); err != nil {
		return err
	}
	if l.opts.Images == nil {
		return ErrNotFound
	}
	return l.opts.Images.Retry(actor, name)
}

// ImagesFor returns the ready images a session of ide can start from, in
// configuration order. Without a catalogue, nil: the IDE's own image is used.
func (l *Launcher) ImagesFor(ide string) []Image {
	if l.opts.Images == nil {
		return nil
	}
	return l.opts.Images.Ready(ide)
}

// HasCatalogue says whether sessions start from the catalogue.
func (l *Launcher) HasCatalogue() bool { return l.opts.Images != nil }
