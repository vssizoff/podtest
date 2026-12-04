package web

import (
	"context"
	stdjson "encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"podtest/internal/auth"
	"podtest/internal/authorization"
	"podtest/internal/catalog"
	"podtest/internal/db"
)

type workspacePermissions struct {
	authorization.Client
	allowed map[string]string
}

func (p workspacePermissions) Check(_ context.Context, _, permission, object string) (bool, error) {
	return permission == "can_view" || p.allowed[object] == permission, nil
}

func TestWorkspaceCatalog(t *testing.T) {
	dsn := os.Getenv("PODTEST_WORKSPACE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set PODTEST_WORKSPACE_TEST_DATABASE_URL to a disposable empty PostgreSQL database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const userID = "10000000-0000-4000-8000-000000000001"
	permissions := workspacePermissions{allowed: map[string]string{}}
	a := &api{catalog: catalog.Manager{Pool: pool, Auth: authorization.NewManager(permissions)}}
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, display_name) VALUES ($1,'Workspace test')`, userID); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"problem", "contest", "course"} {
		t.Run(typ, func(t *testing.T) {
			for n := 1; n <= 27; n++ {
				id := fmt.Sprintf("20000000-0000-4000-8000-%012d", n)
				if _, err := pool.Exec(ctx, `INSERT INTO `+typ+`s (id,title,created_by,archived_at)
					VALUES ($1,'Workspace item',$2,CASE WHEN $3 = 27 THEN now() END)`, id, userID, n); err != nil {
					t.Fatal(err)
				}
				if n >= 26 {
					permission := "can_manage"
					if typ == "problem" {
						permission = "can_edit"
					}
					permissions.allowed[typ+":"+id] = permission
				}
			}
			getPage := func(query string) catalog.Page {
				t.Helper()
				r := httptest.NewRequest(http.MethodGet, "/"+typ+"s?"+query, nil)
				r = r.WithContext(context.WithValue(ctx, userKey, auth.User{ID: userID}))
				w := httptest.NewRecorder()
				a.list(typ)(w, r)
				var page catalog.Page
				if w.Code != http.StatusOK || stdjson.Unmarshal(w.Body.Bytes(), &page) != nil {
					t.Fatalf("list failed: %d %s", w.Code, w.Body)
				}
				return page
			}
			if visible := getPage(""); len(visible.Items) != 25 {
				t.Fatalf("unscoped list lost visible items: %+v", visible)
			}
			first := getPage("scope=workspace")
			if len(first.Items) != 0 || first.Next == "" {
				t.Fatalf("expected empty page with continuation: %+v", first)
			}
			last := getPage("scope=workspace&after=" + first.Next)
			if len(last.Items) != 1 || last.Next != "" || last.Items[0].ID != "20000000-0000-4000-8000-000000000026" {
				t.Fatalf("expected only the permitted, unarchived item: %+v", last)
			}
			if item := last.Items[0]; item.CanManage != (typ != "problem") || item.CanEdit != (typ == "problem") {
				t.Fatalf("unexpected permission flags: %+v", item)
			}
		})
	}
}
