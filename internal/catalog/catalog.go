package catalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"podtest/internal/authorization"
	"podtest/internal/db"
)

type Manager struct {
	Pool *pgxpool.Pool
	Auth *authorization.Manager
}
type Item struct {
	ID               string     `json:"id"`
	Title            string     `json:"title"`
	Description      string     `json:"description"`
	CreatedAt        time.Time  `json:"created_at"`
	CanManage        bool       `json:"can_manage"`
	CanEdit          bool       `json:"can_edit,omitempty"`
	Status           string     `json:"status,omitempty"`
	StartsAt         *time.Time `json:"starts_at,omitempty"`
	EndsAt           *time.Time `json:"ends_at,omitempty"`
	OpenRegistration bool       `json:"open_registration,omitempty"`
	Registered       bool       `json:"registered,omitempty"`
	Hidden           bool       `json:"hidden,omitempty"`
}
type Input struct {
	Title            string `json:"title"`
	Description      string `json:"description"`
	OpenRegistration *bool  `json:"open_registration,omitempty"`
}
type Page struct {
	Items []Item `json:"items"`
	Next  string `json:"next,omitempty"`
}
type kind struct{ table, role string }

var kinds = map[string]kind{"course": {"courses", "owner"}, "contest": {"contests", "manager"}, "problem": {"problems", "owner"}, "material": {"theory_materials", "owner"}}
var ErrInvalid = errors.New("title must contain 1–200 characters and description must be at most 16000 bytes")
var ErrDenied = errors.New("permission denied")

func (m Manager) Allowed(ctx context.Context, user, permission, typ, id string) (bool, error) {
	// Pending revocations deny access while PostgreSQL and OpenFGA converge.
	var pending bool
	if err := m.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM authorization_outbox WHERE remove AND published_at IS NULL)`).Scan(&pending); err != nil {
		return false, err
	}
	if pending {
		return false, authorization.ErrUnavailable
	}
	if typ == "contest" && permission != "can_manage" && permission != "can_edit" {
		var hidden bool
		if err := m.Pool.QueryRow(ctx, `SELECT COALESCE((SELECT hidden FROM contests WHERE id=$1),false)`, id).Scan(&hidden); err != nil {
			return false, err
		}
		if hidden {
			manager, err := m.Auth.Check(ctx, "user:"+user, "can_manage", "contest:"+id)
			if err != nil || !manager || permission != "can_submit" {
				return manager, err
			}
		}
	}
	if typ == "contest" && (permission == "can_view" || permission == "can_submit" || permission == "can_view_results") {
		var student bool
		if err := m.Pool.QueryRow(ctx, `SELECT course_contest_student($1,$2) AND EXISTS (SELECT FROM contests WHERE id=$1 AND archived_at IS NULL)`, id, user).Scan(&student); err != nil || student {
			return student, err
		}
	}
	if typ == "course" && permission == "can_view" {
		var student bool
		if err := m.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM course_memberships m JOIN courses c ON c.id=m.course_id WHERE c.id=$1 AND m.user_id=$2 AND m.role='student' AND c.archived_at IS NULL)`, id, user).Scan(&student); err != nil || student {
			return student, err
		}
	}
	return m.Auth.Check(ctx, "user:"+user, permission, typ+":"+id)
}
func (m Manager) Require(ctx context.Context, user, permission, typ, id string) error {
	ok, err := m.Allowed(ctx, user, permission, typ, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrDenied
	}
	return nil
}
func (m Manager) List(ctx context.Context, user, typ, after string) (Page, error) {
	return m.list(ctx, user, typ, after, false)
}

func (m Manager) ListWorkspace(ctx context.Context, user, typ, after string) (Page, error) {
	return m.list(ctx, user, typ, after, true)
}

func (m Manager) list(ctx context.Context, user, typ, after string, workspace bool) (Page, error) {
	k := kinds[typ]
	rows, err := m.Pool.Query(ctx, `SELECT `+itemColumns(typ)+` FROM `+k.table+` WHERE archived_at IS NULL AND (NULLIF($1,'')::uuid IS NULL OR id>NULLIF($1,'')::uuid) ORDER BY id LIMIT 25`, after)
	if err != nil {
		return Page{}, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[record])
	if err != nil {
		return Page{}, err
	}
	page := Page{Items: []Item{}}
	permission := "can_view"
	if workspace {
		permission = "can_manage"
		if typ == "problem" {
			permission = "can_edit"
		}
	}
	for _, item := range items {
		allowed, err := m.Allowed(ctx, user, permission, typ, item.ID)
		if err != nil {
			return Page{}, err
		}
		if !allowed {
			continue
		}
		manager := permission == "can_manage"
		if !manager {
			manager, err = m.Allowed(ctx, user, "can_manage", typ, item.ID)
			if err != nil {
				return Page{}, err
			}
		}
		result := item.dto(manager)
		result.CanEdit = typ == "problem" && (permission == "can_edit" || manager)
		page.Items = append(page.Items, result)
	}
	if len(items) == 25 {
		page.Next = items[len(items)-1].ID
	}
	return page, nil
}

func (m Manager) CourseDirectory(ctx context.Context, user, after, scope string) (Page, error) {
	if scope == "archived" {
		return m.archivedCourses(ctx, user, after)
	}
	discover := scope == "open"
	rows, err := m.Pool.Query(ctx, `SELECT id,title,description,created_at,open_registration FROM courses c
		WHERE archived_at IS NULL AND id > COALESCE(NULLIF($2,'')::uuid,'00000000-0000-0000-0000-000000000000')
		AND (CASE WHEN $3 THEN open_registration ELSE true END)
		AND EXISTS (SELECT FROM course_memberships m WHERE m.course_id=c.id AND m.user_id=$1 AND m.role='student') <> $3
		ORDER BY id LIMIT 26`, user, after, discover)
	if err != nil {
		return Page{}, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item Item, err error) {
		item.Registered = !discover
		err = row.Scan(&item.ID, &item.Title, &item.Description, &item.CreatedAt, &item.OpenRegistration)
		return
	})
	page := Page{Items: items}
	if len(items) > 25 {
		page.Items = items[:25]
		page.Next = items[24].ID
	}
	return page, err
}

func (m Manager) archivedCourses(ctx context.Context, user, after string) (Page, error) {
	rows, err := m.Pool.Query(ctx, `SELECT id,title,description,created_at FROM courses c
		WHERE archived_at IS NOT NULL AND (NULLIF($2,'')::uuid IS NULL OR id>NULLIF($2,'')::uuid)
		AND (open_registration OR EXISTS (SELECT FROM course_memberships m WHERE m.course_id=c.id AND m.user_id=$1) OR c.created_by=$1)
		ORDER BY id LIMIT 26`, user, after)
	if err != nil {
		return Page{}, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item Item, err error) {
		err = row.Scan(&item.ID, &item.Title, &item.Description, &item.CreatedAt)
		return
	})
	page := Page{Items: items}
	if len(items) > 25 {
		page.Items = items[:25]
		page.Next = items[24].ID
	}
	return page, err
}

type record struct {
	ID, Title, Description string
	CreatedAt              time.Time
	Status                 string
	StartsAt, EndsAt       *time.Time
	Hidden                 bool
}

func (r record) dto(manager bool) Item {
	return Item{ID: r.ID, Title: r.Title, Description: r.Description, CreatedAt: r.CreatedAt, CanManage: manager, Status: r.Status, StartsAt: r.StartsAt, EndsAt: r.EndsAt, Hidden: r.Hidden}
}

func itemColumns(typ string) string {
	if typ == "contest" {
		return "id,title,description,created_at,status,starts_at,ends_at,hidden"
	}
	return "id,title,description,created_at,''::text,NULL::timestamptz,NULL::timestamptz,false"
}
func (m Manager) Get(ctx context.Context, user, typ, id string) (Item, error) {
	if err := m.Require(ctx, user, "can_view", typ, id); err != nil {
		return Item{}, err
	}
	manager, err := m.Allowed(ctx, user, "can_manage", typ, id)
	if err != nil {
		return Item{}, err
	}
	rows, err := m.Pool.Query(ctx, `SELECT `+itemColumns(typ)+` FROM `+kinds[typ].table+` WHERE id=$1 AND archived_at IS NULL`, id)
	if err != nil {
		return Item{}, err
	}
	r, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[record])
	item := r.dto(manager)
	if err == nil && typ == "problem" {
		item.CanEdit = manager
		if !manager {
			item.CanEdit, err = m.Allowed(ctx, user, "can_edit", typ, id)
		}
	}
	if err == nil && typ == "course" {
		err = m.Pool.QueryRow(ctx, `SELECT open_registration,EXISTS(SELECT FROM course_memberships WHERE course_id=$1 AND user_id=$2 AND role='student') FROM courses WHERE id=$1`, id, user).Scan(&item.OpenRegistration, &item.Registered)
	}
	return item, err
}
func input(in Input) (Input, error) {
	in.Title = strings.TrimSpace(in.Title)
	if len([]rune(in.Title)) == 0 || len([]rune(in.Title)) > 200 || len(in.Description) > 16000 {
		return in, ErrInvalid
	}
	return in, nil
}
func (m Manager) Create(ctx context.Context, user, typ string, in Input) (Item, error) {
	in, err := input(in)
	if err != nil {
		return Item{}, err
	}
	k := kinds[typ]
	r := record{Title: in.Title, Description: in.Description}
	var grant authorization.Tuple
	var grantID int64
	err = db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO `+k.table+`(created_by,title,description) VALUES($1,$2,$3) RETURNING id,created_at`, user, in.Title, in.Description).Scan(&r.ID, &r.CreatedAt); err != nil {
			return err
		}
		switch typ {
		case "course", "contest":
			if _, err := tx.Exec(ctx, fmt.Sprintf(`INSERT INTO %s_memberships(%s_id,user_id,role) VALUES($1,$2,$3)`, typ, typ), r.ID, user, k.role); err != nil {
				return err
			}
		}
		if typ == "contest" {
			r.Status = "draft"
			if _, err := tx.Exec(ctx, `INSERT INTO contest_settings(contest_id) VALUES($1)`, r.ID); err != nil {
				return err
			}
		}
		if typ == "course" {
			if _, err := tx.Exec(ctx, `UPDATE courses SET open_registration=coalesce($2,false) WHERE id=$1`, r.ID, in.OpenRegistration); err != nil {
				return err
			}
		}
		grant = authorization.Tuple{User: "user:" + user, Relation: k.role, Object: typ + ":" + r.ID}
		return tx.QueryRow(ctx, `INSERT INTO authorization_outbox(subject,relation,object) VALUES ($1,$2,$3) RETURNING id`, grant.User, grant.Relation, grant.Object).Scan(&grantID)
	})
	if err == nil {
		// The committed item must not be reported as a failed create if FGA is down.
		if syncErr := m.Auth.SyncCreation(ctx, m.Pool, grant, grantID); syncErr != nil {
			slog.Warn("initial grant pending in outbox", "object", grant.Object, "error", syncErr)
		}
	}
	return r.dto(true), err
}
func (m Manager) Update(ctx context.Context, user, typ, id string, in Input) (Item, error) {
	if err := m.Require(ctx, user, "can_manage", typ, id); err != nil {
		return Item{}, err
	}
	in, err := input(in)
	if err != nil {
		return Item{}, err
	}
	query := `UPDATE ` + kinds[typ].table + ` SET title=$2,description=$3`
	args := []any{id, in.Title, in.Description}
	if typ == "course" && in.OpenRegistration != nil {
		query += `,open_registration=$4`
		args = append(args, *in.OpenRegistration)
	}
	rows, err := m.Pool.Query(ctx, query+` WHERE id=$1 AND archived_at IS NULL RETURNING `+itemColumns(typ), args...)
	if err != nil {
		return Item{}, err
	}
	r, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[record])
	item := r.dto(true)
	if err == nil && typ == "course" {
		err = m.Pool.QueryRow(ctx, `SELECT open_registration FROM courses WHERE id=$1`, id).Scan(&item.OpenRegistration)
	}
	return item, err
}
func (m Manager) Archive(ctx context.Context, user, typ, id string) error {
	if err := m.Require(ctx, user, "can_manage", typ, id); err != nil {
		return err
	}
	return db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		res, err := tx.Exec(ctx, `UPDATE `+kinds[typ].table+` SET archived_at=now() WHERE id=$1 AND archived_at IS NULL`, id)
		if err != nil {
			return err
		}
		if res.RowsAffected() != 1 {
			return pgx.ErrNoRows
		}
		if typ == "course" {
			ids, err := lockCourseContests(ctx, tx, id)
			if err != nil {
				return err
			}
			for _, contest := range ids {
				if err := dropCourseParticipants(ctx, tx, contest); err != nil {
					return err
				}
			}
		}
		return db.Audit(ctx, tx, user, typ+".archive", id)
	})
}
