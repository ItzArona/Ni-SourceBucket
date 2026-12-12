package database

import (
	"context"
	"path/filepath"
	"testing"

	"ni-sourcebucket/internal/domain"
)

func TestProjectScopedReleaseReservationUsesCanonicalKeys(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err = s.DB().Exec("INSERT INTO users(id,username,password_hash,role,admin_slot,created_at) VALUES('u','u','x','admin',1,1)"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"p", "q"} {
		if err = s.CreateProject(ctx, "u", domain.Project{ID: id, Slug: id, Name: id}); err != nil {
			t.Fatal(err)
		}
	}
	v := domain.Version{ID: "r1", ProjectID: "p", VersionNumber: "v1", Filename: "caf\u00e9.jar"}
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Repository(tx).ReserveRelease(ctx, v, 1); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ version, filename, code string }{{"V1", "other.jar", "VERSION_EXISTS"}, {"V2", "CAFE\u0301.JAR", "FILENAME_EXISTS"}} {
		tx, err = s.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = s.Repository(tx).ReserveRelease(ctx, domain.Version{ID: "r2", ProjectID: "p", VersionNumber: test.version, Filename: test.filename}, 2)
		tx.Rollback()
		if domain.ConflictCode(err) != test.code {
			t.Fatal(err, test.code)
		}
	}
	tx, err = s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Repository(tx).ReserveRelease(ctx, domain.Version{ID: "r3", ProjectID: "q", VersionNumber: "V1", Filename: "caf\u00e9.jar"}, 2); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.DB().QueryRow("SELECT COUNT(*) FROM release_reservations").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}

func TestSchemaV2MigrationAddsProjectCompatibilityWithoutDamagingRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB().Exec("INSERT INTO users(id,username,password_hash,role,admin_slot,created_at) VALUES('u','u','x','admin',1,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB().Exec("INSERT INTO projects(id,owner_id,slug,name,created_at,updated_at) VALUES('p','u','p','P',1,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB().Exec("ALTER TABLE projects DROP COLUMN mc_versions_json"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB().Exec("ALTER TABLE projects DROP COLUMN loaders_json"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB().Exec("PRAGMA user_version=2"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	p, err := reopened.GetProject(context.Background(), "p")
	if err != nil || p.Name != "P" || p.MCVersions == nil || p.Loaders == nil {
		t.Fatal(p, err)
	}
	var version int
	if err = reopened.DB().QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatal(version, err)
	}
}
