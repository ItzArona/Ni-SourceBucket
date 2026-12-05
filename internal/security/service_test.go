package security

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/database"
)

func testService(t *testing.T) (*Service, *database.Store) {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := &config.Config{SetupToken: "setup-secret-for-tests-only-123456789", MasterKey: bytes.Repeat([]byte{1}, 32), SigningSecret: bytes.Repeat([]byte{2}, 32)}
	s, err := New(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

func adminActor(t *testing.T, s *Service) (Actor, string) {
	t.Helper()
	_, raw, err := s.Bootstrap(context.Background(), BootstrapInput{SetupToken: s.cfg.SetupToken, Username: "admin", Password: "secure-password-123"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := s.Authenticate(context.Background(), raw, AuthSession, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return actor, raw
}

func TestBootstrapConcurrentSingleAdminAndSessionRevocation(t *testing.T) {
	s, db := testService(t)
	ctx := context.Background()
	if _, _, err := s.Bootstrap(ctx, BootstrapInput{SetupToken: "wrong", Username: "admin", Password: "secure-password-123"}, "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("wrong setup token accepted", err)
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := s.Bootstrap(ctx, BootstrapInput{SetupToken: s.cfg.SetupToken, Username: "admin", Password: "secure-password-123"}, "127.0.0.1")
			if err == nil {
				successes.Add(1)
			} else if !errors.Is(err, ErrConflict) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal("bootstrap successes", successes.Load())
	}
	var admins int
	if err := db.DB().QueryRow("SELECT COUNT(*) FROM users WHERE role='admin'").Scan(&admins); err != nil {
		t.Fatal(err)
	}
	if admins != 1 {
		t.Fatal("duplicate admins", admins)
	}
	_, raw, err := s.Login(ctx, "admin", "secure-password-123", "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := s.Authenticate(ctx, raw, AuthSession, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Authorize(ctx, actor, ActionProjectsRead, "", "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Authorize(ctx, Actor{ID: actor.ID, Username: actor.Username, Role: "admin"}, ActionProjectsRead, "", "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("forged actor accepted", err)
	}
	if err := s.Logout(ctx, actor, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, raw, AuthSession, "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("revoked session authenticated", err)
	}
	if err := s.Authorize(ctx, actor, ActionProjectsRead, "", "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("cached actor survived logout", err)
	}
}

func TestPasswordBoundsHashesAndEncryption(t *testing.T) {
	for _, p := range []string{"short", strings.Repeat("a", 73), string([]byte{255})} {
		if _, err := HashPassword(p); !errors.Is(err, ErrInvalid) {
			t.Fatal("bad password accepted", err)
		}
	}
	p := strings.Repeat("a", 72)
	hash, err := HashPassword(p)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(hash, p) || VerifyPassword(hash, p+"x") || VerifyPassword(hash, strings.Repeat("b", 72)) {
		t.Fatal("bcrypt compare or length bounds failed")
	}
	first, h1, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	second, h2, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	if first == second || h1 == h2 || h1 != HashSecret(first) {
		t.Fatal("random secret failure")
	}
	key := bytes.Repeat([]byte{7}, 32)
	ct, err := Seal(key, []byte("github-private-secret"), []byte("github:v1"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte("github-private-secret")) {
		t.Fatal("plaintext encrypted credential")
	}
	plain, err := Open(key, ct, []byte("github:v1"))
	if err != nil || string(plain) != "github-private-secret" {
		t.Fatal(err)
	}
	if _, err := Open(key, ct, []byte("other")); err == nil {
		t.Fatal("AAD substitution allowed")
	}
	ct[len(ct)-1] ^= 1
	if _, err := Open(key, ct, []byte("github:v1")); err == nil {
		t.Fatal("ciphertext tampering allowed")
	}
}

func TestTokenScopeRateLimitAndRevocation(t *testing.T) {
	s, db := testService(t)
	actor, _ := adminActor(t, s)
	ctx := context.Background()
	if _, err := db.DB().Exec("INSERT INTO projects(id,owner_id,slug,name,created_at,updated_at) VALUES('p',?,'p','p',1,1)", actor.ID); err != nil {
		t.Fatal(err)
	}
	token, raw, err := s.CreateToken(ctx, actor, TokenInput{Name: "deploy", Actions: []string{ActionDownload}, ProjectIDs: []string{"p"}, IPAllowlist: []string{"192.0.2.0/24"}, RateLimit: 3, ExpiresAt: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if token.Hash != "" {
		t.Fatal("hash exposed")
	}
	if _, err := s.Authenticate(ctx, raw, AuthAPIKey, "198.51.100.1"); !errors.Is(err, ErrForbidden) {
		t.Fatal("IP rejected incorrectly", err)
	}
	keyActor, err := s.Authenticate(ctx, raw, AuthAPIKey, "192.0.2.5")
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct{ action, project string }{{ActionProjectsWrite, "p"}, {ActionDownload, "other"}, {ActionTokensManage, ""}} {
		if err := s.Authorize(ctx, keyActor, check.action, check.project, "192.0.2.5"); !errors.Is(err, ErrForbidden) {
			t.Fatal("scope not enforced", err)
		}
	}
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Authenticate(ctx, raw, AuthAPIKey, "192.0.2.5")
			if err == nil {
				allowed.Add(1)
			} else if !errors.Is(err, ErrRateLimited) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 2 {
		t.Fatal("non-atomic quota", allowed.Load())
	}
	var buckets int
	if err := db.DB().QueryRow("SELECT COUNT(*) FROM rate_buckets").Scan(&buckets); err != nil {
		t.Fatal(err)
	}
	if buckets != 1 {
		t.Fatal("unbounded per minute buckets", buckets)
	}
	if err := s.RevokeToken(ctx, actor, token.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Authorize(ctx, keyActor, ActionDownload, "p", "192.0.2.5"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("revoked key actor accepted", err)
	}
}
