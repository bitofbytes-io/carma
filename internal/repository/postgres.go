package repository

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Postgres struct {
	pool           *pgxpool.Pool
	leaderMu       sync.Mutex
	leaderSessions map[int64]uint32
}

func NewPostgres(ctx context.Context, url string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Postgres{pool: pool}, nil
}

// Ping checks that the database accepts connections.
func (p *Postgres) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

// PoolStat snapshots the connection pool for metrics.
func (p *Postgres) PoolStat() *pgxpool.Stat {
	return p.pool.Stat()
}

func (p *Postgres) Close() {
	p.pool.Close()
}

// dateOnly formats t's calendar date in its own location, so a local Monday is
// stored as that Monday whatever the session time zone.
func dateOnly(t time.Time) string {
	return t.Format(time.DateOnly)
}

func violatesConstraint(err error, code, name string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code && pgErr.ConstraintName == name
}
