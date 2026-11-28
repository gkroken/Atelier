package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gkroken/Atelier/internal/launcher"
)

// Pulls is the image catalogue's PullStore: the image_pulls table, one row per image
// reference. digest and updated_at change only when a pull succeeds, so together they
// say when the image was last pulled, whatever happened since; state and error say how
// the latest attempt went.
type Pulls struct{ pool *pgxpool.Pool }

// NewPulls returns the pull store on a migrated pool.
func NewPulls(pool *pgxpool.Pool) *Pulls { return &Pulls{pool: pool} }

var _ launcher.PullStore = (*Pulls)(nil)

// Pulls implements launcher.PullStore. At is the last successful pull, and is zero
// (with Digest empty) for an image never pulled.
func (p *Pulls) Pulls(ctx context.Context) ([]launcher.PullRecord, error) {
	rows, err := p.pool.Query(ctx, `SELECT image, coalesce(digest, ''), state, coalesce(error, ''), updated_at FROM image_pulls`)
	if err != nil {
		return nil, fmt.Errorf("read image pulls: %w", err)
	}
	defer rows.Close()
	var out []launcher.PullRecord
	for rows.Next() {
		var r launcher.PullRecord
		var state string
		if err := rows.Scan(&r.Reference, &r.Digest, &state, &r.Error, &r.At); err != nil {
			return nil, fmt.Errorf("read image pulls: %w", err)
		}
		r.State = launcher.ImageState(state)
		if r.Digest == "" {
			r.At = time.Time{} // never pulled: updated_at is the first failure
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SavePull implements launcher.PullStore.
func (p *Pulls) SavePull(ctx context.Context, r launcher.PullRecord) error {
	var err error
	if r.State == launcher.ImageReady {
		_, err = p.pool.Exec(ctx, `INSERT INTO image_pulls (image, digest, state, error, updated_at) VALUES ($1, $2, 'ready', NULL, $3)
			ON CONFLICT (image) DO UPDATE SET digest = EXCLUDED.digest, state = 'ready', error = NULL, updated_at = EXCLUDED.updated_at`,
			r.Reference, nullable(r.Digest), r.At)
	} else {
		_, err = p.pool.Exec(ctx, `INSERT INTO image_pulls (image, state, error, updated_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (image) DO UPDATE SET state = EXCLUDED.state, error = EXCLUDED.error`,
			r.Reference, string(r.State), nullable(r.Error), r.At)
	}
	if err != nil {
		return fmt.Errorf("record pull of %s: %w", r.Reference, err)
	}
	return nil
}
