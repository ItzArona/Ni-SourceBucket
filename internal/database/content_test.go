package database

import (
	"context"
	"testing"
	"time"

	"ni-sourcebucket/internal/domain"
)

func TestContentListsAndTransactionRepositoryDoNotDeadlock(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := s.DB().ExecContext(ctx, "INSERT INTO users(id,username,password_hash,role,admin_slot,created_at) VALUES('u','u','hash','admin',1,1)"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(ctx, "u", domain.Project{ID: "p", Slug: "p", Name: "Project", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"v1", "v2"} {
		if err := s.CreateVersion(ctx, domain.Version{ID: id, ProjectID: "p", Name: id, VersionNumber: id, Backend: "local", CreatedAt: 2}); err != nil {
			t.Fatal(err)
		}
	}
	projects, err := s.ListProjects(ctx, "")
	if err != nil || len(projects) != 1 || projects[0].VersionCount != 2 {
		t.Fatal("project list", projects, err)
	}
	versions, err := s.ListVersions(ctx, "p")
	if err != nil || len(versions) != 2 || versions[0].CreatedAt != 2 || versions[0].Backend != "local" {
		t.Fatal("version row scan/deadlock", versions, err)
	}
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	repo := s.Repository(tx)
	if _, err := repo.GetProject(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListVersions(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	if err := repo.PublishVersion(ctx, "p", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordDownload(ctx, "v1"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetProject(ctx, "p")
	if err != nil || p.Downloads != 1 {
		t.Fatal(p, err)
	}
}
