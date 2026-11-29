package launcher

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Who suspended a session, as stored and shown on its row.
const (
	SuspendedByUser = "user"
	SuspendedByIdle = "idle"
	// SuspendedByIdleProgram: by the idle timer's cap, although its BusyCheck said a
	// program was still running (left open, nobody using the session).
	SuspendedByIdleProgram = "idle-program"
	SuspendedByAdmin       = "admin"
)

// MaxNameLen is the longest session name, in characters (the database checks it too).
const MaxNameLen = 80

// ErrName: a session name CleanName refuses.
var ErrName = errors.New("session name not allowed")

// CleanName trims a name the user typed. Empty means no name. It refuses names longer
// than MaxNameLen characters, invalid UTF-8, and control or format characters
// (newlines, bidi overrides), which would garble the row it is shown on.
func CleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxNameLen ||
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return "", ErrName
	}
	return name, nil
}

// Rename sets the name of one of user's live sessions ("" clears it). Only its owner
// may: another user's session is ErrNotFound, as everywhere.
func (l *Launcher) Rename(ctx context.Context, user, id, name string) error {
	name, err := CleanName(name)
	if err != nil {
		return err
	}
	l.mu.Lock()
	s, ok := l.sessions[id]
	ok = ok && s.Owner == user
	l.mu.Unlock()
	if !ok {
		return fmt.Errorf("session %s: %w", id, ErrNotFound)
	}
	sctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	if err := l.store.Rename(sctx, id, name); err != nil {
		return fmt.Errorf("rename session %s: %w", id, err)
	}
	l.mu.Lock()
	s.Name = name
	l.mu.Unlock()
	return nil
}
