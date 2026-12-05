package database

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"ni-sourcebucket/internal/domain"
)

func TestRepositoryScopesPairedVersionsAndRollbackDurability(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "scopes.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.DB().ExecContext(ctx, "INSERT INTO users(id,username,password_hash,role,admin_slot,created_at) VALUES('u','u','hash','admin',1,1)"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"allowed", "private"} {
		if err := s.CreateProject(ctx, "u", domain.Project{ID: id, Slug: id, Name: id, CreatedAt: 1, UpdatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateVersion(ctx, domain.Version{ID: "version", ProjectID: "allowed", Name: "version", VersionNumber: "1", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	repo := s.Repository(tx)
	for _, test := range []struct {
		ids  []string
		want int
	}{
		{nil, 0},
		{[]string{}, 0},
		{[]string{"allowed"}, 1},
		{[]string{"allowed", "allowed"}, 1},
		{[]string{"allowed') OR 1=1 --"}, 0},
		{[]string{"*"}, 2},
	} {
		projects, err := repo.ListProjectsByIDs(ctx, test.ids)
		if err != nil || len(projects) != test.want {
			t.Fatalf("repository scope count=%d want=%d err=%v", len(projects), test.want, err)
		}
	}
	if err := repo.PublishVersion(ctx, "private", "version"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("published a version using another project", err)
	}
	if err := repo.DeleteVersion(ctx, "private", "version"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("deleted a version using another project", err)
	}
	if err := repo.PublishVersion(ctx, "allowed", "version"); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordDownload(ctx, "version"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO signed_links(id,secret_hash,version_id,project_id,created_by,creator_secret_hash,creator_is_api,expires_at,max_uses,created_at) VALUES('mismatch',?,'version','private','u',?,0,2,1,1)", bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)); err == nil {
		t.Fatal("signed link foreign key accepted mismatched project/version")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := s.IsPublishedVersion(ctx, "allowed", "version"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("rollback persisted a publication", err)
	}
	version, err := s.GetVersion(ctx, "version")
	if err != nil || version.Downloads != 0 {
		t.Fatal("rollback persisted download", err)
	}
	if err := s.PublishVersion(ctx, "allowed", "version"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.RecordDownload(ctx, "version"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	version, err = reopened.GetVersion(ctx, "version")
	if err != nil || version.Downloads != 24 {
		t.Fatal("download counter not durable", version.Downloads, err)
	}
	project, err := reopened.GetProject(ctx, "allowed")
	if err != nil || project.Downloads != version.Downloads {
		t.Fatal("project/version counters diverged", project.Downloads, err)
	}
	var violations int
	rows, err := reopened.DB().QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		violations++
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if violations != 0 {
		t.Fatal("foreign key violations after restart", violations)
	}
}

func TestSQLiteEscapedPathSingleConnectionAndPermissionErrors(t *testing.T) {
	for _, path := range []string{"file:test.db?_pragma=foreign_keys(0)", "file::memory:", "bad\x00name"} {
		if store, err := Open(path); err == nil {
			_ = store.Close()
			t.Fatal("arbitrary URI accepted", path)
		}
	}
	root := t.TempDir()
	// '?' is not a legal Windows filename; '#' and '%' still exercise URI escaping.
	name := "bucket # %25.db"
	if runtime.GOOS != "windows" {
		name = "bucket ?_pragma=foreign_keys(0) # %25.db"
	}
	path := filepath.Join(root, name)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if s.DB().Stats().MaxOpenConnections != 1 {
		t.Fatal("SQLite connection pool is not bounded to one")
	}
	var foreign int
	if err := s.DB().QueryRow("PRAGMA foreign_keys").Scan(&foreign); err != nil || foreign != 1 {
		t.Fatal("filename changed SQLite DSN pragmas", foreign, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("escaped URI opened a different file", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root); err == nil {
		t.Fatal("directory accepted as database file")
	}
	blocker := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(blocker, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(blocker, "bucket.db")); err == nil {
		t.Fatal("invalid database parent accepted")
	}
	if runtime.GOOS != "windows" {
		readonly := filepath.Join(root, "read-only.db")
		if err := os.WriteFile(readonly, nil, 0o400); err != nil {
			t.Fatal(err)
		}
		if file, err := os.OpenFile(readonly, os.O_RDWR, 0); err == nil {
			_ = file.Close()
			t.Skip("process can bypass filesystem permissions")
		}
		if _, err := Open(readonly); err == nil {
			t.Fatal("unwritable database accepted")
		}
	}
}
