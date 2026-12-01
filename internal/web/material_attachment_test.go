package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"podtest/internal/auth"
	"podtest/internal/authorization"
	"podtest/internal/catalog"
	"podtest/internal/db"
)

type materialPermissions struct {
	authorization.Client
	manage, view bool
}

func (p *materialPermissions) Check(_ context.Context, _, permission, object string) (bool, error) {
	return (permission == "can_manage" && strings.HasPrefix(object, "contest:") && p.manage) ||
		(permission == "can_view" && strings.HasPrefix(object, "material:") && p.view), nil
}

func TestMaterialRevisionRequest(t *testing.T) {
	if dsn := os.Getenv("PODTEST_MATERIAL_TEST_DATABASE_URL"); dsn != "" {
		ctx := context.Background()
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatal(err)
		}
		for _, p := range []materialPermissions{{view: true}, {manage: true}} {
			a := &api{catalog: catalog.Manager{Pool: pool, Auth: authorization.NewManager(&p)}}
			checkMaterialRevisionRequest(t, a, `{"material_revision_id":"00000000-0000-4000-8000-000000000004"}`, http.StatusForbidden)
		}
	}
	// These requests must be rejected before authorization or any database write.
	a := &api{}
	checkMaterialRevisionRequest(t, a, `{"material_revision_id":`, http.StatusBadRequest)
	checkMaterialRevisionRequest(t, a, `{"material_revision_id":"00000000-0000-4000-8000-000000000004","visibility":"contest"}`, http.StatusBadRequest)
	checkMaterialRevisionRequest(t, a, `{"material_revision_id":"invalid"}`, http.StatusUnprocessableEntity)
}

func checkMaterialRevisionRequest(t *testing.T, a *api, body string, want int) {
	t.Helper()
	router := chi.NewRouter()
	router.Put("/contests/{id}/materials/{materialId}/attachment/revision", a.changeMaterialRevision)
	r := httptest.NewRequest(http.MethodPut, "/contests/00000000-0000-4000-8000-000000000001/materials/00000000-0000-4000-8000-000000000002/attachment/revision", strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), userKey, auth.User{ID: "00000000-0000-4000-8000-000000000003"}))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("request %s: got %d, want %d: %s", body, w.Code, want, w.Body.String())
	}
}
