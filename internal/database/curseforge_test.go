package database

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"ni-sourcebucket/internal/domain"
)

func TestCurseForgeIDsPersistAndSerializeAcrossStores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ids.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	ctx := context.Background()
	const workers = 32
	ids := make(chan int64, workers)
	errors := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			store := []*Store{first, second}[i%2]
			id, err := store.CurseForgeID(ctx, "project", "same-native")
			if err != nil {
				errors <- err
				return
			}
			ids <- id
		}(i)
	}
	wg.Wait()
	close(ids)
	close(errors)
	for err := range errors {
		t.Error(err)
	}
	var expected int64
	for id := range ids {
		if expected == 0 {
			expected = id
		}
		if id != expected || id <= 0 {
			t.Fatalf("concurrent IDs differ: %d vs %d", id, expected)
		}
	}
	fileID, err := first.CurseForgeID(ctx, "file", "same-native")
	if err != nil || fileID == expected {
		t.Fatalf("kind collision: %d %v", fileID, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	again, err := reopened.CurseForgeID(ctx, "project", "same-native")
	if err != nil || again != expected {
		t.Fatalf("restart changed ID: %d %v", again, err)
	}
	seen := map[int64]bool{expected: true, fileID: true}
	for i := 0; i < workers; i++ {
		id, err := reopened.CurseForgeID(ctx, "project", fmt.Sprint("new-", i))
		if err != nil || seen[id] {
			t.Fatalf("duplicate/new ID: %d %v", id, err)
		}
		seen[id] = true
	}
	for _, kind := range []string{"", "version", "invalid"} {
		if _, err := reopened.CurseForgeID(ctx, kind, "x"); err == nil {
			t.Error("invalid kind accepted")
		}
	}
	if _, err := reopened.CurseForgeID(ctx, "file", ""); err == nil {
		t.Error("empty native ID accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := reopened.CurseForgeID(cancelled, "file", "cancelled"); err == nil {
		t.Error("cancelled context accepted")
	}
	if _, err := first.CurseForgeID(ctx, "file", "closed"); err == nil {
		t.Error("closed DB accepted")
	}
}

func TestCurseForgeV3MigrationPreservesContentAndPublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.DB().Exec(`INSERT INTO users(id,username,password_hash,role,admin_slot,created_at) VALUES('u','u','hash','admin',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateProject(ctx, "u", domain.Project{ID: "p", Slug: "p", Name: "Project", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"draft", "published"} {
		if err := store.CreateVersion(ctx, domain.Version{ID: id, ProjectID: "p", Name: id, Filename: id + ".jar", VersionNumber: id, MCVersions: []string{"1.21.1"}, CreatedAt: 2}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PublishVersion(ctx, "p", "published"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec("DROP TABLE curseforge_ids; PRAGMA user_version=3"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var version int
	if err := reopened.DB().QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 4 {
		t.Fatalf("migration: %d %v", version, err)
	}
	project, err := reopened.GetProject(ctx, "p")
	if err != nil || project.Name != "Project" {
		t.Fatalf("project lost: %+v %v", project, err)
	}
	all, err := reopened.ListVersions(ctx, "p")
	if err != nil || len(all) != 2 {
		t.Fatalf("versions lost: %d %v", len(all), err)
	}
	published, err := reopened.Repository(nil).ListPublishedVersions(ctx, "p")
	if err != nil || len(published) != 1 || published[0].ID != "published" {
		t.Fatalf("draft leaked: %+v %v", published, err)
	}
	if _, err := reopened.CurseForgeID(ctx, "project", "p"); err != nil {
		t.Fatal(err)
	}
}

func TestCurseForgeIDInt32ExhaustionRollsBack(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.DB().Exec(`INSERT INTO curseforge_ids(numeric_id,kind,native_id) VALUES(2147483647,'project','last')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CurseForgeID(context.Background(), "file", "overflow"); err == nil {
		t.Fatal("int32 overflow accepted")
	}
	var count int
	if err := store.DB().QueryRow("SELECT count(*) FROM curseforge_ids").Scan(&count); err != nil || count != 1 {
		t.Fatalf("failed allocation persisted: %d %v", count, err)
	}
}
