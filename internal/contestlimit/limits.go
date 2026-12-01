package contestlimit

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

const Problems = 250
const Participants = 5000

var ErrProblems = errors.New("a contest can have at most 250 attached tasks")
var ErrParticipants = errors.New("a contest can have at most 5000 active participants")
var ErrScoreboard = errors.New("scoreboard is unavailable because this contest exceeds a supported limit")

// The caller holds the contest row lock for the entire write transaction.
func CheckAttachment(ctx context.Context, tx pgx.Tx, contest string) error {
	var full bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM contest_problems WHERE contest_id=$1 AND detached_at IS NULL OFFSET $2)`, contest, Problems-1).Scan(&full)
	if err == nil && full {
		return ErrProblems
	}
	return err
}

// Existing active registrations may be repeated even above the limit.
// The caller holds the contest row lock for the entire write transaction.
func CheckActivation(ctx context.Context, tx pgx.Tx, contest, user string) error {
	var full bool
	err := tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM contest_participants WHERE contest_id=$1 AND user_id=$2 AND status='active')
		AND EXISTS(SELECT FROM contest_participants WHERE contest_id=$1 AND status='active' OFFSET $3)`, contest, user, Participants-1).Scan(&full)
	if err == nil && full {
		return ErrParticipants
	}
	return err
}
