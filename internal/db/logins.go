package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gkroken/Atelier/internal/login"
)

// Logins is the sign-in store's Persist on PostgreSQL: the logins and login_cookies
// tables, hashes only (docs/design/schema.md, the user's Q4).
type Logins struct{ pool *pgxpool.Pool }

// NewLogins returns the sign-in persistence on a migrated pool.
func NewLogins(pool *pgxpool.Pool) *Logins { return &Logins{pool: pool} }

var _ login.Persist = (*Logins)(nil)

// Save implements login.Persist, recording the account (name and ID) as well.
func (l *Logins) Save(ctx context.Context, s login.Saved) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO accounts (name, uid) VALUES ($1, $2)
			ON CONFLICT (name) DO UPDATE SET uid = EXCLUDED.uid, last_seen = now()`, s.Account, s.UID); err != nil {
			return fmt.Errorf("record account %s: %w", s.Account, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO logins (main_hash, account, uid, method, created_at, last_seen)
			VALUES ($1, $2, $3, $4, $5, $6)`, s.Main[:], s.Account, s.UID, s.Method, s.Created, s.Seen); err != nil {
			return fmt.Errorf("record sign-in: %w", err)
		}
		return nil
	})
}

// AddCookie implements login.Persist.
func (l *Logins) AddCookie(ctx context.Context, main, cookie [32]byte) error {
	if _, err := l.pool.Exec(ctx, `INSERT INTO login_cookies (hash, login) VALUES ($1, $2)`, cookie[:], main[:]); err != nil {
		return fmt.Errorf("record sessions cookie: %w", err)
	}
	return nil
}

// Seen implements login.Persist. It never moves last use backwards.
func (l *Logins) Seen(ctx context.Context, main [32]byte, at time.Time) error {
	if _, err := l.pool.Exec(ctx, `UPDATE logins SET last_seen = greatest(last_seen, $2) WHERE main_hash = $1`, main[:], at); err != nil {
		return fmt.Errorf("record sign-in use: %w", err)
	}
	return nil
}

// Delete implements login.Persist; the cookies go with their sign-in (ON DELETE
// CASCADE).
func (l *Logins) Delete(ctx context.Context, mains [][32]byte) error {
	if len(mains) == 0 {
		return nil
	}
	bs := make([][]byte, len(mains))
	for i := range mains {
		bs[i] = mains[i][:]
	}
	if _, err := l.pool.Exec(ctx, `DELETE FROM logins WHERE main_hash = ANY($1)`, bs); err != nil {
		return fmt.Errorf("delete sign-ins: %w", err)
	}
	return nil
}

// Load implements login.Persist. The account ID is the one the sign-in was made
// with (migration 0003), which login.NewPersistent compares with the OS's now.
func (l *Logins) Load(ctx context.Context) ([]login.Saved, error) {
	rows, err := l.pool.Query(ctx, `SELECT g.main_hash, g.account, g.uid, g.method, g.created_at, g.last_seen,
			coalesce(array_agg(c.hash) FILTER (WHERE c.hash IS NOT NULL), '{}')
		FROM logins g LEFT JOIN login_cookies c ON c.login = g.main_hash
		GROUP BY g.main_hash`)
	if err != nil {
		return nil, fmt.Errorf("load sign-ins: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (login.Saved, error) {
		var s login.Saved
		var main []byte
		var cookies [][]byte
		var uid int64
		if err := row.Scan(&main, &s.Account, &uid, &s.Method, &s.Created, &s.Seen, &cookies); err != nil {
			return s, err
		}
		if len(main) != 32 {
			return s, fmt.Errorf("sign-in hash of %d bytes", len(main))
		}
		s.Main = [32]byte(main)
		s.UID = int(uid)
		for _, c := range cookies {
			if len(c) != 32 {
				return s, fmt.Errorf("cookie hash of %d bytes", len(c))
			}
			s.Cookies = append(s.Cookies, [32]byte(c))
		}
		return s, nil
	})
	if err != nil {
		return nil, fmt.Errorf("load sign-ins: %w", err)
	}
	return out, nil
}
