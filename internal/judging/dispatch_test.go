package judging

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Advance both independent worker loops once in integration fixtures.
func dispatch(ctx context.Context, pool *pgxpool.Pool, js jobPublisher) error {
	if err := admitQueued(ctx, pool); err != nil {
		return err
	}
	return publishJob(ctx, pool, js)
}
