package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	stdjson "encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"podtest/internal/auth"
	"podtest/internal/db"
)

func TestAdminAccess(t *testing.T) {
	dsn := os.Getenv("PODTEST_ADMIN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const admin = "10000000-0000-4000-8000-000000000001"
	const viewer = "10000000-0000-4000-8000-000000000002"
	exec(`INSERT INTO users(id,display_name) VALUES ($1,'Admin'),($2,'Viewer')`, admin, viewer)
	exec(`INSERT INTO site_admins(user_id,bootstrap) VALUES ($1,true)`, admin)
	for token, user := range map[string]string{"admin-session": admin, "viewer-session": viewer} {
		digest := sha256.Sum256([]byte(token))
		exec(`INSERT INTO auth_sessions(session_token_hash,user_id,expires_at) VALUES ($1,$2,now()+interval '5 minutes')`, digest[:], user)
	}
	exec(`INSERT INTO invokers(id,protocol_version,capabilities,capacity,load,last_heartbeat) VALUES
		(gen_random_uuid(),1,ARRAY['standard'],1,0,now()),
		(gen_random_uuid(),1,ARRAY[]::text[],0,0,now()),
		(gen_random_uuid(),1,ARRAY['standard'],1,0,now()-interval '1 minute')`)
	const origin = "http://localhost:8088"
	sessions, err := auth.NewSessions(pool, nil, origin, true)
	if err != nil {
		t.Fatal(err)
	}
	router := Router(pool, sessions, nil, nil)
	request := func(method, path, token string, csrf bool, expected int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/admin/"+path, nil)
		if token != "" {
			r.AddCookie(&http.Cookie{Name: "podtest_session", Value: token})
		}
		if csrf {
			digest := sha256.Sum256([]byte("csrf-v1:" + token))
			r.Header.Set("Origin", origin)
			r.Header.Set("X-CSRF-Token", base64.RawURLEncoding.EncodeToString(digest[:]))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != expected {
			t.Fatalf("%s %s: want %d, got %d: %s", method, path, expected, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	for _, path := range []string{"invokers", "courses", "contests", "problems", "submissions", "queue", "users"} {
		request(http.MethodGet, path, "", false, 401)
		request(http.MethodGet, path, "viewer-session", false, 403)
		request(http.MethodGet, path, "admin-session", false, 200)
	}
	var page struct{ Items []adminInvoker }
	if err := stdjson.Unmarshal(request(http.MethodGet, "invokers", "admin-session", false, 200), &page); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]int{}
	for _, item := range page.Items {
		statuses[item.Status]++
	}
	if statuses["online"] != 1 || statuses["offline"] != 1 || statuses["unavailable"] != 1 {
		t.Fatalf("unexpected Invoker statuses: %v", statuses)
	}
	request(http.MethodPut, "admins/"+viewer, "viewer-session", true, 403)
	request(http.MethodPut, "admins/"+viewer, "admin-session", false, 403)
	request(http.MethodPut, "admins/"+viewer, "admin-session", true, 204)
	request(http.MethodGet, "queue", "viewer-session", false, 200)
}
