package catalog

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"podtest/internal/authorization"
	"podtest/internal/contestlimit"
	"podtest/internal/db"
)

type LinkInput struct {
	ContestID string `json:"contest_id"`
	Position  int    `json:"position"`
	Hidden    *bool  `json:"hidden,omitempty"`
}

func (m Manager) RemoveParticipant(ctx context.Context, actor, contest, user string) error {
	if err := m.Require(ctx, actor, "can_manage", "contest", contest); err != nil {
		return err
	}
	return db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		if err := lockContest(ctx, tx, contest); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE contest_participants SET direct_registration=false,status=CASE WHEN course_contest_student($1,$2) THEN 'active' ELSE 'inactive' END WHERE contest_id=$1 AND user_id=$2`, contest, user); err != nil {
			return err
		}
		if err := authorization.Enqueue(ctx, tx, authorization.Tuple{User: "user:" + user, Relation: "participant", Object: "contest:" + contest}, true); err != nil {
			return err
		}
		return db.Audit(ctx, tx, actor, "contest.participant.remove", contest)
	})
}
func (m Manager) Link(ctx context.Context, user, course, contest string, position int, remove bool, hidden *bool) error {
	if err := m.Require(ctx, user, "can_manage", "course", course); err != nil {
		return err
	}
	if err := m.Require(ctx, user, "can_manage", "contest", contest); err != nil {
		return err
	}
	return db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		if err := lockCourse(ctx, tx, course); err != nil {
			return err
		}
		if err := lockContest(ctx, tx, contest); err != nil {
			return err
		}
		if remove {
			if _, err := tx.Exec(ctx, `DELETE FROM course_contests WHERE course_id=$1 AND contest_id=$2`, course, contest); err != nil {
				return err
			}
			if err := dropCourseParticipants(ctx, tx, contest); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(ctx, `INSERT INTO course_contests(course_id,contest_id,position) VALUES($1,$2,$3) ON CONFLICT(course_id,contest_id) DO UPDATE SET position=excluded.position`, course, contest, position); err != nil {
				return err
			}
			if hidden != nil {
				if _, err := tx.Exec(ctx, `UPDATE contests SET hidden=$2 WHERE id=$1`, contest, *hidden); err != nil {
					return err
				}
			}
			if err := enrollCourseStudents(ctx, tx, course, contest, ""); err != nil {
				return err
			}
		}
		if err := authorization.Enqueue(ctx, tx, authorization.Tuple{User: "course:" + course, Relation: "course", Object: "contest:" + contest}, remove); err != nil {
			return err
		}
		action := "course.contest.link"
		if remove {
			action = "course.contest.unlink"
		}
		return db.Audit(ctx, tx, user, action, contest)
	})
}
func (m Manager) CourseContests(ctx context.Context, user, course string) ([]Item, error) {
	if err := m.Require(ctx, user, "can_view", "course", course); err != nil {
		return nil, err
	}
	rows, err := m.Pool.Query(ctx, `SELECT c.id,c.title,c.description,c.created_at,c.status,c.starts_at,c.ends_at,c.hidden FROM contests c JOIN course_contests l ON l.contest_id=c.id JOIN courses cr ON cr.id=l.course_id WHERE l.course_id=$1 AND c.archived_at IS NULL AND cr.archived_at IS NULL ORDER BY l.position,c.id`, course)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[record])
	if err != nil {
		return nil, err
	}
	out := []Item{}
	for _, item := range items {
		can, err := m.Allowed(ctx, user, "can_view", "contest", item.ID)
		if err != nil {
			return nil, err
		}
		if !can {
			continue
		}
		manager, err := m.Allowed(ctx, user, "can_manage", "contest", item.ID)
		if err != nil {
			return nil, err
		}
		if item.Hidden && !manager {
			continue
		}
		out = append(out, item.dto(manager))
		if len(out) == 250 {
			break
		}
	}
	return out, nil
}

func (m Manager) SetCourseContestHidden(ctx context.Context, user, course, contest string, hidden bool) error {
	if err := m.Require(ctx, user, "can_manage", "course", course); err != nil {
		return err
	}
	if err := m.Require(ctx, user, "can_manage", "contest", contest); err != nil {
		return err
	}
	return db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		if err := lockCourse(ctx, tx, course); err != nil {
			return err
		}
		res, err := tx.Exec(ctx, `UPDATE contests SET hidden=$3 WHERE id=$2 AND archived_at IS NULL
			AND EXISTS (SELECT FROM course_contests WHERE course_id=$1 AND contest_id=$2)`, course, contest, hidden)
		if err != nil {
			return err
		}
		if res.RowsAffected() != 1 {
			return pgx.ErrNoRows
		}
		return db.Audit(ctx, tx, user, "contest.visibility", contest)
	})
}

func (m Manager) RegisterCourse(ctx context.Context, user, course string) error {
	return db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		var open, registered bool
		if err := tx.QueryRow(ctx, `SELECT open_registration, EXISTS (SELECT FROM course_memberships WHERE course_id=$1 AND user_id=$2 AND role='student') FROM courses WHERE id=$1 AND archived_at IS NULL FOR UPDATE`, course, user).Scan(&open, &registered); err != nil {
			return err
		}
		if registered {
			return nil
		}
		if !open {
			return ErrDenied
		}
		if err := setStudent(ctx, tx, course, user, false); err != nil {
			return err
		}
		return db.Audit(ctx, tx, user, "course.register", course)
	})
}

type Settings struct {
	Status               string     `json:"status"`
	Hidden               *bool      `json:"hidden,omitempty"`
	StartsAt             *time.Time `json:"starts_at"`
	EndsAt               *time.Time `json:"ends_at"`
	SelfRegistration     bool       `json:"self_registration"`
	ScoreboardVisibility string     `json:"scoreboard_visibility"`
	MaxQueuedSubmissions *int       `json:"max_queued_submissions"`
}

var ErrSettings = errors.New("invalid contest settings")

func (m Manager) Settings(ctx context.Context, user, id string, in *Settings) (out Settings, err error) {
	permission := "can_view"
	if in != nil {
		permission = "can_manage"
	}
	if err = m.Require(ctx, user, permission, "contest", id); err != nil {
		return
	}
	if in == nil {
		err = m.Pool.QueryRow(ctx, `SELECT c.status,c.starts_at,c.ends_at,s.self_registration,s.scoreboard_visibility,s.max_queued_submissions,c.hidden FROM contests c JOIN contest_settings s ON s.contest_id=c.id WHERE c.id=$1 AND c.archived_at IS NULL`, id).Scan(&out.Status, &out.StartsAt, &out.EndsAt, &out.SelfRegistration, &out.ScoreboardVisibility, &out.MaxQueuedSubmissions, &out.Hidden)
		return
	}
	if (in.Status != "draft" && in.Status != "open" && in.Status != "closed") || (in.ScoreboardVisibility != "private" && in.ScoreboardVisibility != "contest") || (in.StartsAt != nil && in.EndsAt != nil && !in.EndsAt.After(*in.StartsAt)) || (in.MaxQueuedSubmissions != nil && *in.MaxQueuedSubmissions < 1) {
		return out, ErrSettings
	}
	err = db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `UPDATE contests SET status=$2,starts_at=$3,ends_at=$4,hidden=coalesce($5,hidden)
			WHERE id=$1 AND archived_at IS NULL RETURNING hidden`, id, in.Status, in.StartsAt, in.EndsAt, in.Hidden).Scan(&in.Hidden); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE contest_settings SET self_registration=$2,scoreboard_visibility=$3,max_queued_submissions=$4 WHERE contest_id=$1`, id, in.SelfRegistration, in.ScoreboardVisibility, in.MaxQueuedSubmissions); err != nil {
			return err
		}
		return db.Audit(ctx, tx, user, "contest.settings", id)
	})
	return *in, err
}

type Participant struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
}

func (m Manager) Participants(ctx context.Context, user, contest string) ([]Participant, error) {
	if err := m.Require(ctx, user, "can_manage", "contest", contest); err != nil {
		return nil, err
	}
	rows, err := m.Pool.Query(ctx, `SELECT p.id,p.user_id,u.display_name,p.status FROM contest_participants p JOIN users u ON u.id=p.user_id WHERE p.contest_id=$1 ORDER BY p.registered_at,p.id LIMIT 250`, contest)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Participant])
}
func (m Manager) Register(ctx context.Context, actor, contest, user string, self bool) error {
	permission := "can_manage"
	if self {
		permission = "can_view"
		user = actor
	}
	if err := m.Require(ctx, actor, permission, "contest", contest); err != nil {
		return err
	}
	grant := authorization.Tuple{User: "user:" + user, Relation: "participant", Object: "contest:" + contest}
	var grantID int64
	err := db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		var open, registration bool
		err := tx.QueryRow(ctx, `SELECT c.status='open' AND (c.starts_at IS NULL OR c.starts_at<=now()) AND (c.ends_at IS NULL OR c.ends_at>now()),s.self_registration FROM contests c JOIN contest_settings s ON s.contest_id=c.id WHERE c.id=$1 AND c.archived_at IS NULL FOR UPDATE OF c`, contest).Scan(&open, &registration)
		if err != nil {
			return err
		}
		if self && !(open && registration) {
			return ErrDenied
		}
		if err := contestlimit.CheckActivation(ctx, tx, contest, user); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO contest_participants(contest_id,user_id) VALUES($1,$2) ON CONFLICT(contest_id,user_id) DO UPDATE SET status='active',direct_registration=true`, contest, user); err != nil {
			return err
		}
		if err = tx.QueryRow(ctx, `INSERT INTO authorization_outbox(subject,relation,object) VALUES($1,$2,$3) RETURNING id`, grant.User, grant.Relation, grant.Object).Scan(&grantID); err != nil {
			return err
		}
		return db.Audit(ctx, tx, actor, "contest.register", contest)
	})
	if err == nil {
		_ = m.Auth.SyncCreation(ctx, m.Pool, grant, grantID)
	}
	return err
}

func (m Manager) Role(ctx context.Context, actor, typ, id, user, role string, remove bool) error {
	if typ == "course" && (role != "manager" && role != "teacher" && role != "student" && role != "viewer") {
		return ErrSettings
	}
	if typ == "contest" && role != "viewer" && role != "manager" {
		return ErrSettings
	}
	if err := m.Require(ctx, actor, "can_manage", typ, id); err != nil {
		return err
	}
	if typ == "contest" && role == "manager" && actor == user && remove {
		return ErrSettings
	}
	return db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		if typ == "course" && role == "student" {
			if err := lockCourse(ctx, tx, id); err != nil {
				return err
			}
			if err := setStudent(ctx, tx, id, user, remove); err != nil {
				return err
			}
			return db.Audit(ctx, tx, actor, typ+".role", id)
		}
		if typ == "contest" && role == "manager" && remove {
			var owner string
			if err := tx.QueryRow(ctx, `SELECT created_by FROM contests WHERE id=$1`, id).Scan(&owner); err != nil {
				return err
			}
			if owner == user {
				return ErrSettings
			}
		}
		table, col := typ+"_memberships", typ+"_id"
		query := `INSERT INTO ` + table + `(` + col + `,user_id,role) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`
		if remove {
			query = `DELETE FROM ` + table + ` WHERE ` + col + `=$1 AND user_id=$2 AND role=$3`
		}
		if _, err := tx.Exec(ctx, query, id, user, role); err != nil {
			return err
		}
		if err := authorization.Enqueue(ctx, tx, authorization.Tuple{User: "user:" + user, Relation: role, Object: typ + ":" + id}, remove); err != nil {
			return err
		}
		return db.Audit(ctx, tx, actor, typ+".role", id)
	})
}

func lockCourse(ctx context.Context, tx pgx.Tx, id string) error {
	var found string
	return tx.QueryRow(ctx, `SELECT id FROM courses WHERE id=$1 AND archived_at IS NULL FOR UPDATE`, id).Scan(&found)
}

func lockContest(ctx context.Context, tx pgx.Tx, id string) error {
	var found string
	return tx.QueryRow(ctx, `SELECT id FROM contests WHERE id=$1 AND archived_at IS NULL FOR UPDATE`, id).Scan(&found)
}

func lockCourseContests(ctx context.Context, tx pgx.Tx, course string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT c.id FROM contests c JOIN course_contests l ON l.contest_id=c.id WHERE l.course_id=$1 AND c.archived_at IS NULL ORDER BY c.id FOR UPDATE OF c`, course)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func setStudent(ctx context.Context, tx pgx.Tx, course, user string, remove bool) error {
	contests, err := lockCourseContests(ctx, tx, course)
	if err != nil {
		return err
	}
	if remove {
		if _, err := tx.Exec(ctx, `DELETE FROM course_memberships WHERE course_id=$1 AND user_id=$2 AND role='student'`, course, user); err != nil {
			return err
		}
		for _, contest := range contests {
			if err := dropCourseParticipants(ctx, tx, contest); err != nil {
				return err
			}
		}
		return authorization.Enqueue(ctx, tx, authorization.Tuple{User: "user:" + user, Relation: "student", Object: "course:" + course}, true)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO course_memberships(course_id,user_id,role) VALUES($1,$2,'student') ON CONFLICT DO NOTHING`, course, user); err != nil {
		return err
	}
	for _, contest := range contests {
		if err := enrollCourseStudents(ctx, tx, course, contest, user); err != nil {
			return err
		}
	}
	return nil
}

func dropCourseParticipants(ctx context.Context, tx pgx.Tx, contest string) error {
	_, err := tx.Exec(ctx, `UPDATE contest_participants SET status='inactive' WHERE contest_id=$1 AND status='active' AND NOT direct_registration AND NOT course_contest_student(contest_id,user_id)`, contest)
	return err
}

func enrollCourseStudents(ctx context.Context, tx pgx.Tx, course, contest, onlyUser string) error {
	rows, err := tx.Query(ctx, `SELECT m.user_id FROM course_memberships m WHERE m.course_id=$1 AND m.role='student' AND (NULLIF($2,'') IS NULL OR m.user_id=NULLIF($2,'')::uuid) AND NOT EXISTS (SELECT FROM contest_participants p WHERE p.contest_id=$3 AND p.user_id=m.user_id AND p.status='active')`, course, onlyUser, contest)
	if err != nil {
		return err
	}
	users, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(users) == 0 {
		return err
	}
	var active int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM contest_participants WHERE contest_id=$1 AND status='active'`, contest).Scan(&active); err != nil {
		return err
	}
	if active+len(users) > contestlimit.Participants {
		return contestlimit.ErrParticipants
	}
	_, err = tx.Exec(ctx, `INSERT INTO contest_participants(contest_id,user_id,direct_registration) SELECT $1,id::uuid,false FROM unnest($2::text[]) AS x(id) ON CONFLICT(contest_id,user_id) DO UPDATE SET status='active',direct_registration=false`, contest, users)
	return err
}
