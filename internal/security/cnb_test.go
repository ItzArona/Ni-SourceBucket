package security

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
)

func TestCNBCredentialsEncryptionPreservationAndRestart(t *testing.T) {
	s, db := testService(t)
	admin, _ := adminActor(t, s)
	ctx := context.Background()
	secret := "cnb_PRIVATE_TOKEN_NEVER_IN_PLAINTEXT"
	c := domain.CNBConfig{AuthMode: "pat", Token: secret, Repo: "org/group/private", Branch: "main"}
	if err := s.SetCNB(ctx, admin, c); err != nil {
		t.Fatal(err)
	}
	var ciphertext []byte
	if err := db.DB().QueryRow("SELECT value FROM settings WHERE key='cnb'").Scan(&ciphertext); err != nil || bytes.Contains(ciphertext, []byte(secret)) {
		t.Fatal("CNB credential is not encrypted", err)
	}
	c.Token, c.Repo = "", "org/group/other"
	if err := s.SetCNB(ctx, admin, c); err != nil {
		t.Fatal(err)
	}
	c.Token = secret
	got, err := s.CNBCredentials(ctx)
	if err != nil || got != c {
		t.Fatal("blank save lost the PAT", err)
	}
	fresh := &config.Config{SetupToken: s.cfg.SetupToken, MasterKey: bytes.Clone(s.master), SigningSecret: bytes.Clone(s.signing)}
	restarted, err := New(db, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := restarted.CNBCredentials(ctx); err != nil || got != c {
		t.Fatal("restart lost CNB credentials", err)
	}
	if err := s.SetCNB(ctx, admin, domain.CNBConfig{AuthMode: "app", Token: secret, Repo: c.Repo}); !errors.Is(err, ErrInvalid) {
		t.Fatal("CNB accepted non-PAT authentication", err)
	}
	if err := s.SetCNB(ctx, Actor{}, c); err == nil {
		t.Fatal("anonymous CNB write")
	}
	if err := s.SetCNB(ctx, admin, domain.CNBConfig{AuthMode: "none"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.CNBCredentials(ctx); err != nil || got != (domain.CNBConfig{AuthMode: "none"}) {
		t.Fatal("disconnect retained CNB credentials", err)
	}
	if err := s.SetCNB(ctx, admin, c); err != nil {
		t.Fatal(err)
	}
	if err := db.DB().QueryRow("SELECT value FROM settings WHERE key='cnb'").Scan(&ciphertext); err != nil {
		t.Fatal(err)
	}
	ciphertext[len(ciphertext)-1] ^= 1
	if _, err := db.DB().Exec("UPDATE settings SET value=? WHERE key='cnb'", ciphertext); err != nil {
		t.Fatal(err)
	}
	if _, err := New(db, fresh); err == nil {
		t.Fatal("corrupt CNB credentials silently accepted at startup")
	}
}

func TestVersionReplicaConcurrentMergeAndDeletedVersion(t *testing.T) {
	s, db := testService(t)
	admin, _ := adminActor(t, s)
	p, v := publishedTestVersion(t, s, admin)
	ctx := context.Background()
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, backend := range []string{"cnb_release", "github_release"} {
		wg.Add(1)
		go func(backend string) {
			defer wg.Done()
			_, err := s.AddVersionReplica(ctx, admin, p.ID, v.ID, domain.StoredObject{Backend: backend, Size: v.Size, Key: backend})
			errs <- err
		}(backend)
	}
	wg.Wait()
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	stored, err := db.GetVersion(ctx, v.ID)
	if err != nil || len(stored.StorageBackends) != 3 || stored.Storage.Backend != "local" {
		t.Fatal("concurrent replica merge lost a copy", err, stored.StorageBackends)
	}
	replica := domain.StoredObject{Backend: "cnb_release", Size: v.Size}
	if _, err := s.AddVersionReplica(ctx, admin, p.ID, v.ID, replica); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate replica accepted", err)
	}
	replica.Backend, replica.Size = "cnb_release", v.Size+1
	if _, err := s.AddVersionReplica(ctx, admin, p.ID, v.ID, replica); !errors.Is(err, ErrInvalid) {
		t.Fatal("wrong replica size accepted", err)
	}
	replica.Size = v.Size
	if _, err := s.AddVersionReplica(ctx, Actor{}, p.ID, v.ID, replica); err == nil {
		t.Fatal("anonymous replica write")
	}
	if err := s.DeleteVersion(ctx, admin, p.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddVersionReplica(ctx, admin, p.ID, v.ID, replica); !errors.Is(err, ErrNotFound) {
		t.Fatal("replica resurrected a deleted version", err)
	}
}
