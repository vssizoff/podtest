package scoreboard

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"podtest/internal/authorization"
	"podtest/internal/catalog"
	"podtest/internal/contestlimit"
	"podtest/internal/db"
	"podtest/internal/problem"
)

type registrationAuth struct{ authorization.Client }

func (registrationAuth) Check(context.Context, string, string, string) (bool, error) {
	return true, nil
}
func (registrationAuth) Write(context.Context, []authorization.Tuple, []authorization.Tuple) error {
	return nil
}

func TestContestBoundaries(t *testing.T) {
	dsn := os.Getenv("PODTEST_CONTEST_LIMIT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pool, err := pgxpool.New(ctx, dsn)
	must(err)
	defer pool.Close()
	must(db.Migrate(ctx, pool))
	var owner, contest, task, revision, bundle string
	must(pool.QueryRow(ctx, `WITH u AS (INSERT INTO users(display_name) VALUES('Owner') RETURNING id),
		c AS (INSERT INTO contests(title,created_by,status) SELECT 'Limits',id,'open' FROM u RETURNING id),
		cs AS (INSERT INTO contest_settings(contest_id,self_registration) SELECT id,true FROM c),
		p AS (INSERT INTO problems(title,created_by) SELECT 'Task',id FROM u RETURNING id),
		r AS (INSERT INTO problem_revisions(problem_id,revision_number,execution_format,grader_mode) SELECT p.id,1,'standard','manual' FROM p RETURNING id),
		st AS (INSERT INTO problem_statements(revision_id,locale,source,rendered_html,renderer_version,digest) SELECT id,'en','fixture','fixture','1',repeat('0',64) FROM r),
		lang AS (INSERT INTO problem_revision_languages(revision_id,language_id) SELECT r.id,l.id FROM r,languages l WHERE l.code='python3'),
		b AS (INSERT INTO artifacts(storage_key,digest,size,media_type,kind) VALUES(gen_random_uuid()::text,repeat('0',64),0,'application/octet-stream','fixture') RETURNING id)
		SELECT u.id,c.id,p.id,r.id,b.id FROM u,c,p,r,b`).Scan(&owner, &contest, &task, &revision, &bundle))
	_, err = pool.Exec(ctx, `UPDATE problem_revisions SET status='published',published_at=now(),digest=repeat('0',64),bundle_artifact_id=$2 WHERE id=$1`, revision, bundle)
	must(err)
	_, err = pool.Exec(ctx, `INSERT INTO contest_problems(contest_id,problem_id,problem_revision_id,position,max_score)
		SELECT $1,$2,$3,g,1 FROM generate_series(1,$4::int) g`, contest, task, revision, contestlimit.Problems-1)
	must(err)
	_, err = pool.Exec(ctx, `WITH u AS (INSERT INTO users(display_name) SELECT 'Participant '||g FROM generate_series(1,$2::int) g RETURNING id)
		INSERT INTO contest_participants(contest_id,user_id) SELECT $1,id FROM u`, contest, contestlimit.Participants-1)
	must(err)
	var other string
	must(pool.QueryRow(ctx, `INSERT INTO users(display_name) VALUES('Last applicant') RETURNING id`).Scan(&other))
	race := func(limit error, write func(int) error) {
		t.Helper()
		start := make(chan struct{})
		results := make(chan error, 2)
		for i := range 2 {
			go func() { <-start; results <- write(i) }()
		}
		close(start)
		a, b := <-results, <-results
		if !(a == nil && errors.Is(b, limit) || b == nil && errors.Is(a, limit)) {
			t.Fatalf("last place: got %v and %v, want one success and %v", a, b, limit)
		}
	}
	race(contestlimit.ErrProblems, func(i int) error {
		_, err := (problem.Manager{Pool: pool}).Attach(ctx, owner, contest, problem.AttachInput{
			ProblemID: task, RevisionID: revision, MaxScore: "1", VerdictVisibility: "summary", Position: contestlimit.Problems + i})
		return err
	})
	users := [2]string{owner, other}
	registrations := catalog.Manager{Pool: pool, Auth: authorization.NewManager(registrationAuth{})}
	_, err = pool.Exec(ctx, `INSERT INTO contest_participants(contest_id,user_id,status) VALUES($1,$2,'inactive')`, contest, other)
	must(err)
	race(contestlimit.ErrParticipants, func(i int) error { return registrations.Register(ctx, owner, contest, users[i], i == 0) })
	var own, unused string
	must(pool.QueryRow(ctx, `SELECT user_id FROM contest_participants WHERE contest_id=$1 AND user_id IN ($2,$3) AND status='active'`, contest, owner, other).Scan(&own))
	unused = owner
	if own == owner {
		unused = other
	}
	must(registrations.Register(ctx, owner, contest, own, false))
	m := Manager{Pool: pool}
	board, err := m.Get(ctx, "", contest, true)
	must(err)
	if len(board.Rows) != contestlimit.Participants || len(board.Problems) != contestlimit.Problems {
		t.Fatalf("truncated boundary board: %d rows, %d tasks", len(board.Rows), len(board.Problems))
	}
	board, err = m.Get(ctx, own, contest, false)
	must(err)
	if len(board.Rows) != 1 || len(board.Participants) != 1 || board.Participants[0].UserID != own || board.Rows[0].Rank != 1 {
		t.Fatal("own row missing or misranked at capacity")
	}
	// Simulate old data or a write made outside the application.
	_, err = pool.Exec(ctx, `INSERT INTO contest_participants(contest_id,user_id) VALUES($1,$2) ON CONFLICT(contest_id,user_id) DO UPDATE SET status='active'`, contest, unused)
	must(err)
	if board, err = m.Get(ctx, own, contest, false); !errors.Is(err, contestlimit.ErrScoreboard) || len(board.Rows) != 0 {
		t.Fatalf("oversize participants got a board or wrong error: %v", err)
	}
	_, err = pool.Exec(ctx, `UPDATE contest_participants SET status='inactive' WHERE contest_id=$1 AND user_id=$2`, contest, unused)
	must(err)
	_, err = pool.Exec(ctx, `INSERT INTO contest_problems(contest_id,problem_id,problem_revision_id,position,max_score) VALUES($1,$2,$3,900,1)`, contest, task, revision)
	must(err)
	if board, err = m.Get(ctx, "", contest, true); !errors.Is(err, contestlimit.ErrScoreboard) || len(board.Rows) != 0 {
		t.Fatalf("oversize tasks got a board or wrong error: %v", err)
	}
}
