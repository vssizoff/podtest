package material

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"podtest/internal/db"
	"podtest/internal/statement"
)

func TestChangeRevisionPreservesAttachment(t *testing.T) {
	dsn := os.Getenv("PODTEST_MATERIAL_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	var user, contest, unattached string
	must(pool.QueryRow(ctx, `INSERT INTO users(display_name) VALUES('Theory manager') RETURNING id`).Scan(&user))
	must(pool.QueryRow(ctx, `INSERT INTO contests(title,created_by) VALUES('Theory',$1) RETURNING id`, user).Scan(&contest))
	must(pool.QueryRow(ctx, `INSERT INTO contests(title,created_by) VALUES('Unattached',$1) RETURNING id`, user).Scan(&unattached))
	var id, other string
	must(pool.QueryRow(ctx, `INSERT INTO theory_materials(title,created_by) VALUES('Theory',$1) RETURNING id`, user).Scan(&id))
	must(pool.QueryRow(ctx, `INSERT INTO theory_materials(title,created_by) VALUES('Other',$1) RETURNING id`, user).Scan(&other))
	add := func(material string, n int) (revision string) {
		must(pool.QueryRow(ctx, `INSERT INTO material_revisions(material_id,revision_number,format,source,digest,rendered_html,renderer_version)
			VALUES($1,$2,'markdown','sample',repeat('0',64),'sample','1') RETURNING id`, material, n).Scan(&revision))
		return
	}
	first, second, wrong := add(id, 1), add(id, 2), add(other, 1)
	m := Manager{Pool: pool}
	must(m.Attach(ctx, contest, Attachment{MaterialID: id, RevisionID: first, Position: 37, Visibility: "managers"}))
	if err := m.Attach(ctx, contest, Attachment{MaterialID: id, RevisionID: first, Position: 0, Visibility: "contest", CreateOnly: true}); !errors.Is(err, ErrAlreadyAttached) {
		t.Fatalf("create-only attachment must not replace existing settings: %v", err)
	}
	must(m.ChangeRevision(ctx, contest, id, second))
	must(m.ChangeRevision(ctx, contest, id, second))
	if err := m.ChangeRevision(ctx, contest, id, wrong); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("revision belongs to another material: %v", err)
	}
	if err := m.ChangeRevision(ctx, unattached, id, second); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("missing attachment: %v", err)
	}
	items, err := m.List(ctx, contest)
	must(err)
	if len(items) != 1 || items[0].RevisionID != second || items[0].Position != 37 || items[0].Visibility != "managers" {
		t.Fatalf("unexpected attachment after revision change: %+v", items)
	}
	position := 29
	changed := make(chan error, 1)
	go func() {
		changed <- m.ChangeAttachmentSettings(ctx, contest, id, AttachmentSettings{Position: &position, Visibility: "managers"})
	}()
	err = m.ChangeRevision(ctx, contest, id, first)
	must(<-changed)
	must(err)
	items, err = m.List(ctx, contest)
	must(err)
	if len(items) != 1 || items[0].RevisionID != first || items[0].Position != position || items[0].Visibility != "managers" {
		t.Fatalf("concurrent settings and revision changes must both persist: %+v", items)
	}
	updated, err := m.Update(ctx, user, id, Input{Title: " Edited theory ", Description: "Updated description"})
	must(err)
	if updated.Title != "Edited theory" || updated.Description != "Updated description" {
		t.Fatalf("material metadata was not updated: %+v", updated)
	}
	must(m.Attach(ctx, unattached, Attachment{MaterialID: id, RevisionID: second, Visibility: "contest"}))
	must(m.Detach(ctx, user, contest, id))
	items, err = m.List(ctx, contest)
	must(err)
	if len(items) != 0 {
		t.Fatalf("detached material still listed: %+v", items)
	}
	items, err = m.List(ctx, unattached)
	must(err)
	if len(items) != 1 || items[0].RevisionID != second {
		t.Fatalf("detach changed the attachment in another contest: %+v", items)
	}
	must(m.Attach(ctx, contest, Attachment{MaterialID: id, RevisionID: first, Visibility: "contest"}))

	var file, withFile string
	must(pool.QueryRow(ctx, `INSERT INTO artifacts(storage_key,digest,size,media_type,kind)
		VALUES(gen_random_uuid()::text,repeat('0',64),1,'application/octet-stream','material_attachment') RETURNING id`).Scan(&file))
	must(pool.QueryRow(ctx, `INSERT INTO material_revisions(material_id,revision_number,format,source,digest,rendered_html,renderer_version,attachment_id,attachment_name)
		VALUES($1,3,'markdown','original',repeat('0',64),'original','1',$2,'notes.txt') RETURNING id`, id, file).Scan(&withFile))
	m.Renderer = statement.NewRenderer()
	edited, err := m.CreateRevision(ctx, user, id, RevisionInput{Format: "markdown", Source: "# Edited", KeepAttachmentFrom: withFile}, "", nil)
	must(err)
	var keptFile string
	must(pool.QueryRow(ctx, `SELECT attachment_id FROM material_revisions WHERE id=$1`, edited.ID).Scan(&keptFile))
	if keptFile != file || edited.AttachmentName == nil || *edited.AttachmentName != "notes.txt" {
		t.Fatalf("editing did not preserve the attachment: %+v", edited)
	}
	if _, err := m.CreateRevision(ctx, user, other, RevisionInput{Format: "markdown", Source: "# Edited", KeepAttachmentFrom: withFile}, "", nil); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("reusing an attachment from another material returned %v", err)
	}
}
