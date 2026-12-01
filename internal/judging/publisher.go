package judging

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"podtest/internal/problem"
)

type jobPublisher interface {
	Publish(string, []byte, ...nats.PubOpt) (*nats.PubAck, error)
}

type publication struct {
	id, topic, dedup, token string
	data                    []byte
}

const eligiblePublication = ` FROM outbox_events e JOIN queue_entries q ON q.attempt_id::text=e.dedup_key
	JOIN judging_attempts j ON j.id=q.attempt_id JOIN problem_revisions r ON r.id=j.target_problem_revision_id
	WHERE e.published_at IS NULL AND e.topic IN ($1,$2) AND q.status='queued' AND j.status='queued' AND ` + problem.RunnableRevisionSQL

func reservePublication(ctx context.Context, pool *pgxpool.Pool) (p publication, err error) {
	// A single autocommitted SQL statement: no locks are carried into Publish.
	err = pool.QueryRow(ctx, `WITH candidate AS (SELECT e.id`+eligiblePublication+`
		AND (e.publish_reserved_until IS NULL OR e.publish_reserved_until<=clock_timestamp())
		ORDER BY e.created_at,e.id LIMIT 1 FOR UPDATE OF e SKIP LOCKED)
		UPDATE outbox_events e SET publish_token=gen_random_uuid(),publish_reserved_until=clock_timestamp()+interval '10 seconds'
		FROM candidate c WHERE e.id=c.id RETURNING e.id,e.topic,e.dedup_key,e.publish_token,e.payload`,
		Subject, luaSubject).Scan(&p.id, &p.topic, &p.dedup, &p.token, &p.data)
	return
}

func confirmPublication(ctx context.Context, pool *pgxpool.Pool, p publication) error {
	_, err := pool.Exec(ctx, `UPDATE outbox_events SET published_at=clock_timestamp(),publish_token=NULL,publish_reserved_until=NULL
		WHERE id=$1 AND publish_token=$2 AND published_at IS NULL AND publish_reserved_until>clock_timestamp()`, p.id, p.token)
	return err
}

func publishJob(ctx context.Context, pool *pgxpool.Pool, js jobPublisher) error {
	p, err := reservePublication(ctx, pool)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	publish, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	started := time.Now()
	_, err = js.Publish(p.topic, p.data, nats.MsgId(p.dedup), nats.Context(publish))
	slog.Debug("judging publish latency", "duration_ms", time.Since(started).Milliseconds(), "ack", err == nil)
	if err != nil {
		// Keep the reservation briefly: the broker may have accepted the message
		// already. The next owner sends the same message ID after expiry.
		return err
	}
	return confirmPublication(ctx, pool, p)
}

func runQueuePublisher(ctx context.Context, pool *pgxpool.Pool, url string) {
	for ctx.Err() == nil {
		err := func() error {
			protected := protectedQueue()
			nc, err := connectQueue(url, os.Getenv("PODTEST_NATS_CA"), os.Getenv("PODTEST_NATS_PUBLISHER_SEED"), publisherInbox, protected)
			if err != nil {
				return err
			}
			defer nc.Close()
			js, err := nc.JetStream()
			if err != nil {
				return err
			}
			if !protected {
				setup, cancel := context.WithTimeout(ctx, 10*time.Second)
				err = provisionStandardQueue(setup, js)
				cancel()
				if err != nil {
					return err
				}
			}
			runPublisher(ctx, pool, js)
			return nil
		}()
		if err == nil || ctx.Err() != nil {
			return
		}
		slog.Error("judging queue setup", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func runPublisher(ctx context.Context, pool *pgxpool.Pool, js jobPublisher) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	metrics := time.NewTicker(30 * time.Second)
	defer metrics.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := publishJob(ctx, pool, js); err != nil && ctx.Err() == nil {
				slog.Error("judging outbox", "error", err)
			}
		case <-metrics.C:
			var oldest float64
			var expired int64
			err := pool.QueryRow(ctx, `SELECT coalesce(extract(epoch FROM clock_timestamp()-min(e.created_at)),0)::float8,
				count(*) FILTER (WHERE e.publish_reserved_until<=clock_timestamp())`+eligiblePublication,
				Subject, luaSubject).Scan(&oldest, &expired)
			if err == nil {
				slog.Info("judging outbox health", "oldest_seconds", oldest, "expired_reservations", expired)
			} else if ctx.Err() == nil {
				slog.Warn("judging outbox health unavailable", "error", err)
			}
		}
	}
}
