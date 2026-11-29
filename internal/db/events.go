package db

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gkroken/Atelier/internal/audit"
)

// Events is the audit log's Sink on PostgreSQL: the events table.
type Events struct{ pool *pgxpool.Pool }

// NewEvents returns the audit sink on a migrated pool.
func NewEvents(pool *pgxpool.Pool) *Events { return &Events{pool: pool} }

var _ audit.Sink = (*Events)(nil)

// Write implements audit.Sink: one batch, in one round trip.
func (e *Events) Write(ctx context.Context, events []audit.Event) error {
	b := &pgx.Batch{}
	for _, ev := range events {
		var addr *netip.Addr
		if a, err := netip.ParseAddr(ev.Addr); err == nil {
			a = a.Unmap()
			addr = &a
		}
		detail := ev.Detail
		if detail == nil {
			detail = map[string]string{}
		}
		b.Queue(`INSERT INTO events (at, kind, account, actor, session, addr, detail) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			ev.At, ev.Kind, nullable(ev.Account), nullable(ev.Actor), nullable(ev.Session), addr, detail)
	}
	if err := e.pool.SendBatch(ctx, b).Close(); err != nil {
		return fmt.Errorf("store events: %w", err)
	}
	return nil
}

// ForSession is session id's events, newest first, at most limit of them: an admin
// page's timeline (ui-spec §6.2). Addresses aren't read; the timeline doesn't show them.
func (e *Events) ForSession(ctx context.Context, id string, limit int) ([]audit.Event, error) {
	rows, err := e.pool.Query(ctx, `SELECT at, kind, coalesce(account, ''), coalesce(actor, ''), detail
		FROM events WHERE session = $1 ORDER BY at DESC, id DESC LIMIT $2`, id, limit)
	if err != nil {
		return nil, fmt.Errorf("read events of session %s: %w", id, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (audit.Event, error) {
		ev := audit.Event{Session: id}
		err := r.Scan(&ev.At, &ev.Kind, &ev.Account, &ev.Actor, &ev.Detail)
		return ev, err
	})
	if err != nil {
		return nil, fmt.Errorf("read events of session %s: %w", id, err)
	}
	return out, nil
}

// ForImage is the image catalogue's events for image name (by its name in
// atelier.yaml, so a changed reference keeps its history), newest first, at most
// limit: the image details page. They are rare, so the scan the filter needs is cheap
// next to the events table's size; no index of their own.
func (e *Events) ForImage(ctx context.Context, name string, limit int) ([]audit.Event, error) {
	rows, err := e.pool.Query(ctx, `SELECT at, kind, coalesce(actor, ''), detail
		FROM events WHERE session IS NULL AND kind = ANY($1) AND detail->>'image' = $2
		ORDER BY at DESC, id DESC LIMIT $3`, audit.ImageKinds, name, limit)
	if err != nil {
		return nil, fmt.Errorf("read events of image %s: %w", name, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (audit.Event, error) {
		var ev audit.Event
		err := r.Scan(&ev.At, &ev.Kind, &ev.Actor, &ev.Detail)
		return ev, err
	})
	if err != nil {
		return nil, fmt.Errorf("read events of image %s: %w", name, err)
	}
	return out, nil
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// pruneBatch bounds each delete, so pruning never holds long locks.
const pruneBatch = 5000

// Prune deletes ended sessions and events older than the retention period
// (database.retentionDays, the user's Q3). Live and suspended sessions are never
// touched, however old; neither are accounts or sign-ins (which expire on their own).
func Prune(ctx context.Context, pool *pgxpool.Pool, retention time.Duration) (sessions, events int64, err error) {
	cutoff := time.Now().Add(-retention)
	if sessions, err = pruneLoop(ctx, pool, `DELETE FROM sessions WHERE id IN (
		SELECT id FROM sessions WHERE state = 'ended' AND ended_at < $1 LIMIT $2)`, cutoff); err != nil {
		return sessions, 0, fmt.Errorf("prune sessions: %w", err)
	}
	if events, err = pruneLoop(ctx, pool, `DELETE FROM events WHERE id IN (
		SELECT id FROM events WHERE at < $1 LIMIT $2)`, cutoff); err != nil {
		return sessions, events, fmt.Errorf("prune events: %w", err)
	}
	return sessions, events, nil
}

func pruneLoop(ctx context.Context, pool *pgxpool.Pool, q string, cutoff time.Time) (int64, error) {
	var total int64
	for {
		tag, err := pool.Exec(ctx, q, cutoff, pruneBatch)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < pruneBatch {
			return total, nil
		}
	}
}
