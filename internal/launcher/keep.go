package launcher

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gkroken/Atelier/internal/audit"
)

// ErrKeepNotOffered: Keep running doesn't apply to this session, because the idle
// timer would never suspend it anyway (off, or its IDE's idle detection isn't
// validated), or the option is off in atelier.yaml.
var ErrKeepNotOffered = errors.New("keep running isn't offered for this session")

// KeepFor is how long Keep running lasts once turned on for session s; 0 when it isn't
// offered for s.
func (l *Launcher) KeepFor(s Session) time.Duration {
	if l.opts.KeepRunningMax <= 0 || l.IdleAfter(s) <= 0 {
		return 0
	}
	return l.opts.KeepRunningMax
}

// SetKeepRunning turns user's Keep running on session id on (for KeepFor from now)
// or off, and returns until when it is kept (zero: off). Only the owner can; running
// or suspended alike, so a resumed session keeps the choice.
func (l *Launcher) SetKeepRunning(ctx context.Context, user, id string, on bool) (time.Time, error) {
	l.mu.Lock()
	s, ok := l.sessions[id]
	ok = ok && s.Owner == user
	var snap Session
	if ok {
		snap = *s
	}
	l.mu.Unlock()
	if !ok {
		return time.Time{}, fmt.Errorf("session %s: %w", id, ErrNotFound)
	}
	var until time.Time
	if on {
		d := l.KeepFor(snap)
		if d <= 0 {
			return time.Time{}, fmt.Errorf("session %s: %w", id, ErrKeepNotOffered)
		}
		until = time.Now().Add(d).Truncate(time.Second)
	}
	sctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	if err := l.store.KeepRunning(sctx, id, until); err != nil {
		return time.Time{}, fmt.Errorf("keep session %s running: %w", id, err)
	}
	l.mu.Lock()
	s.KeepUntil = until
	l.mu.Unlock()
	if on {
		l.record(audit.SessionKeepRunning, user, id, "until", until.UTC().Format(time.RFC3339))
	} else {
		l.record(audit.SessionKeepRunning, user, id, "until", "off")
	}
	return until, nil
}
