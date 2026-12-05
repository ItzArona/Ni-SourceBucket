package database

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestOpenMigrationPragmasAndConstraints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bucket.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var foreign, busy, version int
	var journal string
	if err := db.DB().QueryRow("PRAGMA foreign_keys").Scan(&foreign); err != nil {
		t.Fatal(err)
	}
	if err := db.DB().QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil {
		t.Fatal(err)
	}
	if err := db.DB().QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if err := db.DB().QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if foreign != 1 || busy != 5000 || journal != "wal" || version != 1 {
		t.Fatalf("unexpected pragmas: foreign=%d busy=%d journal=%s version=%d", foreign, busy, journal, version)
	}
	if _, err := db.DB().Exec("INSERT INTO users(id,username,password_hash,role,admin_slot,created_at) VALUES('admin','admin','hash','admin',1,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec("INSERT INTO users(id,username,password_hash,role,admin_slot,created_at) VALUES('other','other','hash','admin',1,1)"); err == nil {
		t.Fatal("multiple admins accepted")
	}
	if _, err := db.DB().Exec("INSERT INTO sessions(id,secret_hash,user_id,created_at,expires_at,last_used_at) VALUES('session',?,'missing',1,2,1)", bytes.Repeat([]byte{1}, 32)); err == nil {
		t.Fatal("session FK not enforced")
	}
	if _, err := db.DB().Exec("INSERT INTO sessions(id,secret_hash,user_id,created_at,expires_at,last_used_at) VALUES('session',?,'admin',1,2,1)", []byte("raw-token")); err == nil {
		t.Fatal("short token hash accepted")
	}
	if _, err := db.DB().Exec("INSERT INTO projects(id,owner_id,slug,name,created_at,updated_at) VALUES('p','admin','p','p',1,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec("INSERT INTO versions(id,project_id,name,version_number,created_at) VALUES('v','p','v','1',1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec("INSERT INTO signed_links(id,secret_hash,version_id,project_id,created_by,creator_secret_hash,creator_is_api,expires_at,max_uses,created_at) VALUES('l',?,'v','p','admin',?,0,2,1,1)", bytes.Repeat([]byte{2}, 32), bytes.Repeat([]byte{3}, 32)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec("UPDATE signed_links SET uses=2 WHERE id='l'"); err == nil {
		t.Fatal("uses over max allowed")
	}
	if _, err := db.DB().Exec("DELETE FROM versions WHERE id='v'"); err != nil {
		t.Fatal(err)
	}
	var links int
	if err := db.DB().QueryRow("SELECT COUNT(*) FROM signed_links").Scan(&links); err != nil {
		t.Fatal(err)
	}
	if links != 0 {
		t.Fatal("link did not cascade on version delete")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var admins int
	if err := reopened.DB().QueryRow("SELECT COUNT(*) FROM users").Scan(&admins); err != nil {
		t.Fatal(err)
	}
	if admins != 1 {
		t.Fatal("migration lost data")
	}
}

func TestOpenRejectsEmptyPathAndCloseIsIdempotent(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Fatal("accepted empty path")
	}
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
