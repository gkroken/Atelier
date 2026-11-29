package launcher

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gkroken/Atelier/internal/audit"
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
func (l *Launcher) Terminate(ctx context.Context, actor, id, message string) error {
	s, err := l.AdminGet(ctx, actor, id)
	if err != nil {
		return err
	}
	return l.quit(ctx, s.Owner, id, EndAdmin, actor, CleanMessage(message))
}

// MaxMessage is the longest message an administrator can leave when terminating a
// session, in characters (migration 0006 bounds it too).
const MaxMessage = 500

// CleanMessage is an administrator's message as stored and shown: control characters
// (line breaks included) become spaces, runs of spaces one, trimmed, at most
// MaxMessage characters. Empty: no message.
func CleanMessage(m string) string {
	var b strings.Builder
	space, n := false, 0
	for _, r := range m {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == utf8.RuneError {
			space = b.Len() > 0
			continue
		}
		if n == MaxMessage {
			break
		}
		if space {
			if n+1 == MaxMessage {
				break
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// NoticeFor is how long the owner's home page shows that an administrator ended one
// of their sessions, unless they dismiss it first (ui-spec §5.2).
const NoticeFor = 24 * time.Hour

// Notices is user's sessions an administrator ended in the last NoticeFor that they
// haven't dismissed, newest first.
func (l *Launcher) Notices(ctx context.Context, user string) ([]Notice, error) {
	return l.store.Notices(ctx, user, time.Now().Add(-NoticeFor))
}

// DismissNotice dismisses user's notice for session id. Another user's notice is left
// as it is (the store matches on both).
func (l *Launcher) DismissNotice(ctx context.Context, user, id string) error {
	return l.store.DismissNotice(ctx, user, id)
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

// History reads back recorded events (the events table; db.Events).
type History interface {
	ForSession(ctx context.Context, id string, limit int) ([]audit.Event, error)
	// ForImage is the catalogue's events for image name (pulls, readiness, retries).
	ForImage(ctx context.Context, name string, limit int) ([]audit.Event, error)
}

// AdminImage is image name of the catalogue, with its state, for an administrator;
// ErrNotFound if the catalogue has no image by that name.
func (l *Launcher) AdminImage(ctx context.Context, actor, name string) (Image, error) {
	if err := l.authorize(ctx, actor); err != nil {
		return Image{}, err
	}
	if l.opts.Images == nil {
		return Image{}, ErrNotFound
	}
	im, ok := l.opts.Images.Get(name)
	if !ok {
		return Image{}, ErrNotFound
	}
	return im, nil
}

// AdminImageHistory is image name's events, newest first, at most TimelineLimit, for
// an administrator (ui-spec §6.3, image details). Without a History it is empty.
func (l *Launcher) AdminImageHistory(ctx context.Context, actor, name string) ([]audit.Event, error) {
	if err := l.authorize(ctx, actor); err != nil {
		return nil, err
	}
	if l.opts.History == nil {
		return nil, nil
	}
	evs, err := l.opts.History.ForImage(ctx, name, TimelineLimit)
	if err != nil {
		return nil, fmt.Errorf("history of image %s: %w", name, err)
	}
	return evs, nil
}

// TimelineLimit is how many events a session's timeline shows.
const TimelineLimit = 50

// AdminTimeline is session id's events, newest first, for an administrator (ui-spec
// §6.2). Without a History it is empty.
func (l *Launcher) AdminTimeline(ctx context.Context, actor, id string) ([]audit.Event, error) {
	if err := l.authorize(ctx, actor); err != nil {
		return nil, err
	}
	if l.opts.History == nil {
		return nil, nil
	}
	evs, err := l.opts.History.ForSession(ctx, id, TimelineLimit)
	if err != nil {
		return nil, fmt.Errorf("timeline of session %s: %w", id, err)
	}
	return evs, nil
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
