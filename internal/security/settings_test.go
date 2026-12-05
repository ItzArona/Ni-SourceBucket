package security

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
)

func TestGitHubCredentialsEncryptedRedactedAndRuntimePersistent(t *testing.T) {
	s, db := testService(t)
	admin, _ := adminActor(t, s)
	ctx := context.Background()
	secret := "ghp_PRIVATE_GITHUB_SECRET_ONLY_HASHES_AND_CIPHERTEXT"
	if err := s.SetGitHub(ctx, admin, domain.GitHubConfig{AuthMode: "pat", Token: secret, Repo: "owner/repo", Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	var ciphertext []byte
	if err := db.DB().QueryRow("SELECT value FROM settings WHERE key='github'").Scan(&ciphertext); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ciphertext, []byte(secret)) {
		t.Fatal("GitHub secret stored in plaintext")
	}
	status, err := s.GitHubStatus(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if status.Token != "" || status.PrivateKey != "" || !status.TokenConfigured {
		t.Fatal("secret exposed in status", status)
	}
	credentials, err := s.GitHubCredentials(ctx)
	if err != nil || credentials.Token != secret {
		t.Fatal("storage cannot decrypt saved credentials", err)
	}
	if err := s.SetGitHub(ctx, admin, domain.GitHubConfig{AuthMode: "pat", Repo: "owner/other", Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	credentials, err = s.GitHubCredentials(ctx)
	if err != nil || credentials.Token != secret {
		t.Fatal("redacted save lost secret", err)
	}
	_, key, err := s.CreateToken(ctx, admin, TokenInput{Name: "download", Actions: []string{ActionDownload}, ProjectIDs: []string{}, RateLimit: 10, ExpiresAt: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	actor, err := s.Authenticate(ctx, key, AuthAPIKey, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetGitHub(ctx, actor); !errors.Is(err, ErrForbidden) {
		t.Fatal("API key accessed credentials", err)
	}
	r := config.Runtime{PublicURL: "https://bucket.example", TrustedProxies: []string{"127.0.0.1/32"}, DefaultStorage: "local"}
	if err := s.UpdateRuntime(ctx, admin, r); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.GetRuntime(ctx, admin)
	if err != nil || loaded.PublicURL != r.PublicURL {
		t.Fatal(loaded, err)
	}
	freshCfg := &config.Config{SetupToken: s.cfg.SetupToken, MasterKey: bytes.Clone(s.master), SigningSecret: bytes.Clone(s.signing)}
	restarted, err := New(db, freshCfg)
	if err != nil {
		t.Fatal(err)
	}
	if freshCfg.Runtime().PublicURL != r.PublicURL {
		t.Fatal("persisted runtime not loaded at startup")
	}
	credentials, err = restarted.GitHubCredentials(ctx)
	if err != nil || credentials.Token != secret {
		t.Fatal("credential restart persistence", err)
	}
	if err := s.SetGitHub(ctx, admin, domain.GitHubConfig{AuthMode: "none"}); err != nil {
		t.Fatal(err)
	}
	credentials, err = s.GitHubCredentials(ctx)
	if err != nil || credentials.Token != "" || credentials.AuthMode != "none" {
		t.Fatal("disconnect retained credentials", err)
	}
	if err := s.SetGitHub(ctx, admin, domain.GitHubConfig{AuthMode: "pat", Token: secret}); err != nil {
		t.Fatal(err)
	}
	if err := db.DB().QueryRow("SELECT value FROM settings WHERE key='github'").Scan(&ciphertext); err != nil {
		t.Fatal(err)
	}
	ciphertext[len(ciphertext)-1] ^= 1
	if _, err := db.DB().Exec("UPDATE settings SET value=? WHERE key='github'", ciphertext); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GitHubCredentials(ctx); err == nil {
		t.Fatal("corrupt encrypted credential accepted")
	}
	if _, err := New(db, freshCfg); err == nil {
		t.Fatal("startup silently accepted corruption")
	}
}

func TestHeadlessAdminIsInitializedOnlyOnce(t *testing.T) {
	s, db := testService(t)
	cfg := s.cfg
	cfg.InitAdminUser = "preset"
	cfg.InitAdminPass = "preset-password-123"
	s, err := New(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	status, err := s.BootstrapStatus(context.Background())
	if err != nil || !status.Complete || status.SetupRequired {
		t.Fatal(status, err)
	}
	if _, _, err := s.Login(context.Background(), "preset", "preset-password-123", "127.0.0.1", ""); err != nil {
		t.Fatal(err)
	}
	cfg.InitAdminPass = "not-replaced-password"
	if _, err := New(db, cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Login(context.Background(), "preset", "preset-password-123", "127.0.0.1", ""); err != nil {
		t.Fatal("headless startup changed existing password", err)
	}
}
