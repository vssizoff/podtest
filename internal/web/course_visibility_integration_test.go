package web

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"podtest/internal/authorization"
	"podtest/internal/catalog"
	"podtest/internal/db"
)

type courseTestPermissions struct {
	authorization.Client
	manager string
}

func (p courseTestPermissions) Check(_ context.Context, user, permission, _ string) (bool, error) {
	return user == "user:"+p.manager || permission == "can_submit", nil
}

func TestCourseArchiveAndContestVisibility(t *testing.T) {
	dsn := os.Getenv("PODTEST_COURSE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set PODTEST_COURSE_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.Migrate(ctx, pool))
	newID := func(query string, args ...any) string {
		t.Helper()
		var id string
		must(pool.QueryRow(ctx, query, args...).Scan(&id))
		return id
	}
	manager := newID(`INSERT INTO users(display_name) VALUES ('Manager') RETURNING id`)
	student := newID(`INSERT INTO users(display_name) VALUES ('Student') RETURNING id`)
	visitor := newID(`INSERT INTO users(display_name) VALUES ('Visitor') RETURNING id`)
	course := newID(`INSERT INTO courses(title,created_by,open_registration) VALUES ('Open course',$1,true) RETURNING id`, manager)
	contest := newID(`INSERT INTO contests(title,created_by) VALUES ('Development contest',$1) RETURNING id`, manager)
	m := catalog.Manager{Pool: pool, Auth: authorization.NewManager(courseTestPermissions{manager: manager})}
	must(m.RegisterCourse(ctx, student, course))
	hidden := true
	must(m.Link(ctx, manager, course, contest, 0, false, &hidden))
	for _, permission := range []string{"can_view", "can_submit", "can_view_results"} {
		if err := m.Require(ctx, student, permission, "contest", contest); !errors.Is(err, catalog.ErrDenied) {
			t.Fatalf("hidden contest: student permission %s returned %v", permission, err)
		}
	}
	items, err := m.CourseContests(ctx, student, course)
	must(err)
	if len(items) != 0 {
		t.Fatalf("student can see hidden contest: %+v", items)
	}
	items, err = m.CourseContests(ctx, manager, course)
	must(err)
	if len(items) != 1 || !items[0].Hidden || !items[0].CanManage {
		t.Fatalf("manager did not see hidden contest: %+v", items)
	}
	must(m.SetCourseContestHidden(ctx, manager, course, contest, false))
	must(m.Require(ctx, student, "can_view", "contest", contest))
	must(m.Link(ctx, manager, course, contest, 0, true, nil))
	var active bool
	must(pool.QueryRow(ctx, `SELECT status='active' FROM contest_participants WHERE contest_id=$1 AND user_id=$2`, contest, student).Scan(&active))
	if active {
		t.Fatal("unlinking left a course-only participant active")
	}
	// Acknowledge the fixture's revocation as the authorization outbox worker would.
	_, err = pool.Exec(ctx, `UPDATE authorization_outbox SET published_at=now() WHERE subject=$1 AND object=$2`, "course:"+course, "contest:"+contest)
	must(err)
	must(m.Archive(ctx, manager, "course", course))
	if err := m.RegisterCourse(ctx, visitor, course); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("archived course registration returned %v", err)
	}
	for _, scope := range []string{"archived", "open"} {
		page, err := m.CourseDirectory(ctx, visitor, "", scope)
		must(err)
		found := false
		for _, item := range page.Items {
			found = found || item.ID == course
		}
		if found != (scope == "archived") {
			t.Fatalf("wrong visibility in course directory scope %s: %+v", scope, page)
		}
	}
}
