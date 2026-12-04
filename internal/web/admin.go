package web

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"podtest/internal/db"
	"podtest/internal/judging"
)

const adminPageSize = 50

func (a *api) adminRoutes(r chi.Router) {
	r.Use(a.requireAdmin)
	r.Get("/invokers", adminList(a, adminInvokersSQL, func(x adminInvoker) string { return x.ID }, judging.InvokerHeartbeatMaxAgeSeconds))
	r.Get("/courses", adminList(a, `SELECT id,title,created_at,archived_at,open_registration,''::text,false
		FROM courses WHERE ($1::uuid IS NULL OR id>$1) ORDER BY id LIMIT $2`, func(x adminResource) string { return x.ID }))
	r.Get("/contests", adminList(a, `SELECT id,title,created_at,archived_at,false,status,hidden
		FROM contests WHERE ($1::uuid IS NULL OR id>$1) ORDER BY id LIMIT $2`, func(x adminResource) string { return x.ID }))
	r.Get("/problems", adminList(a, `SELECT id,title,created_at,archived_at,false,''::text,false
		FROM problems WHERE ($1::uuid IS NULL OR id>$1) ORDER BY id LIMIT $2`, func(x adminResource) string { return x.ID }))
	r.Get("/submissions", adminList(a, adminSubmissionsSQL, func(x adminSubmission) string { return x.ID }))
	r.Get("/queue", a.adminQueue)
	r.Get("/users", adminList(a, `SELECT u.id,u.display_name,u.email,u.status,admin.user_id IS NOT NULL
		FROM users u LEFT JOIN site_admins admin ON admin.user_id=u.id
		WHERE ($1::uuid IS NULL OR u.id>$1) ORDER BY u.id LIMIT $2`, func(x adminUser) string { return x.ID }))
	r.Put("/admins/{id}", a.grantAdmin)
}

func (a *api) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.principal(r).IsAdmin {
			problem(w, r, http.StatusForbidden, "forbidden", "administrator access required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func adminList[T any](a *api, query string, id func(T) string, extra ...any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var after *string
		if cursor := r.URL.Query().Get("after"); cursor != "" {
			if !uuidRE.MatchString(cursor) {
				problem(w, r, http.StatusUnprocessableEntity, "invalid_id", "expected a UUID cursor")
				return
			}
			after = &cursor
		}
		args := append([]any{after, adminPageSize + 1}, extra...)
		items, err := queryAdminRows[T](r.Context(), a.pool, query, args...)
		if err != nil {
			a.failure(w, r, err)
			return
		}
		page := struct {
			Items []T    `json:"items"`
			Next  string `json:"next,omitempty"`
		}{Items: items}
		if len(items) > adminPageSize {
			page.Items = items[:adminPageSize]
			page.Next = id(page.Items[adminPageSize-1])
		}
		json(w, http.StatusOK, page)
	}
}

func queryAdminRows[T any](ctx context.Context, pool *pgxpool.Pool, query string, args ...any) ([]T, error) {
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[T])
}

type adminInvoker struct {
	ID              string    `json:"id"`
	LastHeartbeat   time.Time `json:"last_heartbeat"`
	ProtocolVersion int       `json:"protocol_version"`
	Capabilities    []string  `json:"capabilities"`
	Capacity        int       `json:"capacity"`
	Load            int       `json:"load"`
	Status          string    `json:"status"`
}

const adminInvokersSQL = `SELECT id,last_heartbeat,protocol_version,capabilities,capacity,load,
	CASE WHEN last_heartbeat<=statement_timestamp()-make_interval(secs => $3::int) THEN 'offline'
		WHEN capacity=0 THEN 'unavailable' ELSE 'online' END
	FROM invokers WHERE ($1::uuid IS NULL OR id>$1) ORDER BY id LIMIT $2`

type adminResource struct {
	ID               string     `json:"id"`
	Title            string     `json:"title"`
	CreatedAt        time.Time  `json:"created_at"`
	ArchivedAt       *time.Time `json:"archived_at,omitempty"`
	OpenRegistration bool       `json:"open_registration,omitempty"`
	Status           string     `json:"status,omitempty"`
	Hidden           bool       `json:"hidden,omitempty"`
}

type adminSubmission struct {
	ID            string    `json:"id"`
	SubmittedAt   time.Time `json:"submitted_at"`
	ContestID     string    `json:"contest_id"`
	ContestTitle  string    `json:"contest_title"`
	ProblemID     string    `json:"problem_id"`
	ProblemTitle  string    `json:"problem_title"`
	SubmitterID   string    `json:"submitter_id"`
	SubmitterName string    `json:"submitter_name"`
	Language      string    `json:"language"`
	AttemptNumber *int      `json:"attempt_number,omitempty"`
	Status        *string   `json:"status,omitempty"`
	Verdict       *string   `json:"verdict,omitempty"`
}

const adminSubmissionsSQL = `SELECT s.id,s.submitted_at,c.id,c.title,p.id,p.title,u.id,u.display_name,l.code,
	j.attempt_number,j.status,j.verdict
	FROM submissions s JOIN contests c ON c.id=s.contest_id JOIN problems p ON p.id=s.problem_id
	JOIN users u ON u.id=s.submitted_by JOIN languages l ON l.id=s.language_id
	LEFT JOIN LATERAL (SELECT attempt_number,status,verdict FROM judging_attempts WHERE submission_id=s.id
		ORDER BY attempt_number DESC LIMIT 1) j ON true
	WHERE ($1::uuid IS NULL OR (s.submitted_at,s.id)<(SELECT submitted_at,id FROM submissions WHERE id=$1))
	ORDER BY s.submitted_at DESC,s.id DESC LIMIT $2`

func (a *api) adminQueue(w http.ResponseWriter, r *http.Request) {
	var snapshot struct {
		Waiting    int64      `json:"waiting"`
		Queued     int64      `json:"queued"`
		Assigned   int64      `json:"assigned"`
		Running    int64      `json:"running"`
		OldestAt   *time.Time `json:"oldest_at"`
		ObservedAt time.Time  `json:"observed_at"`
	}
	err := a.pool.QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE q.status='waiting'),
		count(*) FILTER (WHERE q.status='queued'),
		count(*) FILTER (WHERE q.status='assigned' AND j.status='assigned'),
		count(*) FILTER (WHERE q.status='assigned' AND j.status='running'),
		min(q.created_at) FILTER (WHERE q.status IN ('waiting','queued')), statement_timestamp()
		FROM queue_entries q JOIN judging_attempts j ON j.id=q.attempt_id WHERE q.status IN ('waiting','queued','assigned')`,
	).Scan(&snapshot.Waiting, &snapshot.Queued, &snapshot.Assigned, &snapshot.Running, &snapshot.OldestAt, &snapshot.ObservedAt)
	if err != nil {
		a.failure(w, r, err)
		return
	}
	json(w, http.StatusOK, snapshot)
}

type adminUser struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Status      string `json:"status"`
	IsAdmin     bool   `json:"is_admin"`
}

func (a *api) grantAdmin(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRE.MatchString(id) {
		problem(w, r, http.StatusUnprocessableEntity, "invalid_id", "expected a UUID")
		return
	}
	err := db.Tx(r.Context(), a.pool, func(tx pgx.Tx) error {
		var user string
		if err := tx.QueryRow(r.Context(), `SELECT id FROM users WHERE id=$1 AND status='active' FOR SHARE`, id).Scan(&user); err != nil {
			return err
		}
		result, err := tx.Exec(r.Context(), `INSERT INTO site_admins(user_id) VALUES($1) ON CONFLICT DO NOTHING`, user)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		return db.Audit(r.Context(), tx, a.principalID(r), "site.admin.grant", user)
	})
	if err != nil {
		a.failure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
