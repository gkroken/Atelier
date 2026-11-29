package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gkroken/Atelier/internal/launcher"
)

// Sessions is the launcher's Store on PostgreSQL: the sessions table, and accounts as
// sessions name them.
type Sessions struct{ pool *pgxpool.Pool }

// NewSessions returns the session store on a migrated pool.
func NewSessions(pool *pgxpool.Pool) *Sessions { return &Sessions{pool: pool} }

var _ launcher.Store = (*Sessions)(nil)

// Begin implements launcher.Store: the account row (name and ID as seen now; an ID
// that changed under a name is updated, the session keeps the one it starts with) and
// the session row, "starting", in one transaction.
func (s *Sessions) Begin(ctx context.Context, r launcher.Record) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO accounts (name, uid) VALUES ($1, $2)
			ON CONFLICT (name) DO UPDATE SET uid = EXCLUDED.uid, last_seen = now()`, r.Owner, r.UID); err != nil {
			return fmt.Errorf("record account %s: %w", r.Owner, err)
		}
		// The profile and the limits it gave, all three or none (no limits configured).
		var profile *string
		var cpus, memory *int64
		if r.Profile != "" {
			c, m := int64(r.CPUs), r.Memory
			profile, cpus, memory = &r.Profile, &c, &m
		}
		if _, err := tx.Exec(ctx, `INSERT INTO sessions (id, account, uid, ide, image, state, state_since, created_at, profile, cpus, memory_bytes, name, folder)
			VALUES ($1, $2, $3, $4, $5, 'starting', $6, $6, $7, $8, $9, $10, $11)`, r.ID, r.Owner, r.UID, r.IDE, r.Image, r.Created, profile, cpus, memory, nullable(r.Name), nullable(r.Folder)); err != nil {
			return fmt.Errorf("record session %s: %w", r.ID, err)
		}
		return nil
	})
}

// move changes a session's state if it is in from, and fails if it isn't: a write
// that finds the row elsewhere is a bug or a second Atelier, not something to paper
// over.
func (s *Sessions) move(ctx context.Context, id, from, to, extra string, args ...any) error {
	q := `UPDATE sessions SET state = '` + to + `', state_since = now()` + extra + ` WHERE id = $1 AND state = '` + from + `'`
	tag, err := s.pool.Exec(ctx, q, append([]any{id}, args...)...)
	if err != nil {
		return fmt.Errorf("session %s: %s -> %s: %w", id, from, to, err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("session %s: not %s", id, from)
	}
	return nil
}

// Started implements launcher.Store.
func (s *Sessions) Started(ctx context.Context, id, containerID, imageID string) error {
	return s.move(ctx, id, launcher.StateStarting, launcher.StateRunning, `, container_id = $2, image_digest = $3`, containerID, imageID)
}

// Stopping implements launcher.Store: from running or suspended.
func (s *Sessions) Stopping(ctx context.Context, id string) error {
	if err := s.move(ctx, id, launcher.StateRunning, launcher.StateStopping, ""); err == nil {
		return nil
	}
	return s.move(ctx, id, launcher.StateSuspended, launcher.StateStopping, "")
}

// Unstop implements launcher.Store.
func (s *Sessions) Unstop(ctx context.Context, id, back string) error {
	if back != launcher.StateRunning && back != launcher.StateSuspended {
		return fmt.Errorf("session %s: can't go back to %q", id, back)
	}
	return s.move(ctx, id, launcher.StateStopping, back, "")
}

// Suspended implements launcher.Store.
func (s *Sessions) Suspended(ctx context.Context, id, by string) error {
	return s.move(ctx, id, launcher.StateRunning, launcher.StateSuspended, `, suspended_by = $2`, nullable(by))
}

// Rename implements launcher.Store.
func (s *Sessions) Rename(ctx context.Context, id, name string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE sessions SET name = $2 WHERE id = $1 AND state <> 'ended'`, id, nullable(name))
	if err != nil {
		return fmt.Errorf("session %s: rename: %w", id, err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("session %s: not live", id)
	}
	return nil
}

// KeepRunning implements launcher.Store.
func (s *Sessions) KeepRunning(ctx context.Context, id string, until time.Time) error {
	var v any
	if !until.IsZero() {
		v = until
	}
	tag, err := s.pool.Exec(ctx, `UPDATE sessions SET keep_running_until = $2 WHERE id = $1 AND state <> 'ended'`, id, v)
	if err != nil {
		return fmt.Errorf("session %s: keep running: %w", id, err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("session %s: not live", id)
	}
	return nil
}

// Resumed implements launcher.Store: from suspended, or from running when the
// suspend couldn't be recorded (atelier-0740cf8-F1).
func (s *Sessions) Resumed(ctx context.Context, id string) error {
	if err := s.move(ctx, id, launcher.StateSuspended, launcher.StateRunning, `, suspended_by = NULL`); err == nil {
		return nil
	}
	return s.move(ctx, id, launcher.StateRunning, launcher.StateRunning, "")
}

// End implements launcher.Store. The row stays, as history (pruned after the
// retention period).
func (s *Sessions) End(ctx context.Context, id, reason, message string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE sessions SET state = 'ended', state_since = now(), ended_at = now(), end_reason = $2,
		end_message = NULLIF($3, '')
		WHERE id = $1 AND state <> 'ended'`, id, reason, message)
	if err != nil {
		return fmt.Errorf("session %s: end: %w", id, err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("session %s: not live", id)
	}
	return nil
}

// Notices implements launcher.Store.
func (s *Sessions) Notices(ctx context.Context, account string, since time.Time) ([]launcher.Notice, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, coalesce(name, ''), ide, ended_at, coalesce(end_message, '')
		FROM sessions WHERE account = $1 AND end_reason = 'admin' AND notice_dismissed_at IS NULL AND ended_at > $2
		ORDER BY ended_at DESC, id`, account, since)
	if err != nil {
		return nil, fmt.Errorf("notices for %s: %w", account, err)
	}
	defer rows.Close()
	var out []launcher.Notice
	for rows.Next() {
		var n launcher.Notice
		if err := rows.Scan(&n.ID, &n.Name, &n.IDE, &n.Ended, &n.Message); err != nil {
			return nil, fmt.Errorf("notices for %s: %w", account, err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("notices for %s: %w", account, err)
	}
	return out, nil
}

// DismissNotice implements launcher.Store. The account is part of the match: another
// account's notice is left as it is.
func (s *Sessions) DismissNotice(ctx context.Context, account, id string) error {
	if _, err := s.pool.Exec(ctx, `UPDATE sessions SET notice_dismissed_at = now()
		WHERE id = $1 AND account = $2 AND end_reason = 'admin' AND notice_dismissed_at IS NULL`, id, account); err != nil {
		return fmt.Errorf("session %s: dismiss notice: %w", id, err)
	}
	return nil
}

// Live implements launcher.Store.
func (s *Sessions) Live(ctx context.Context) ([]launcher.Record, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, account, uid, ide, image, coalesce(image_digest, ''),
		coalesce(container_id, ''), state, created_at, state_since,
		coalesce(profile, ''), coalesce(cpus, 0)::int, coalesce(memory_bytes, 0),
		coalesce(name, ''), coalesce(suspended_by, ''), coalesce(folder, ''), keep_running_until
		FROM sessions WHERE state <> 'ended' ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("live sessions: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (launcher.Record, error) {
		var r launcher.Record
		var uid int64
		var keep *time.Time
		err := row.Scan(&r.ID, &r.Owner, &uid, &r.IDE, &r.Image, &r.ImageID, &r.ContainerID, &r.State, &r.Created, &r.Since, &r.Profile, &r.CPUs, &r.Memory, &r.Name, &r.SuspendedBy, &r.Folder, &keep)
		r.UID = int(uid)
		if keep != nil {
			r.KeepUntil = *keep
		}
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("live sessions: %w", err)
	}
	return out, nil
}
