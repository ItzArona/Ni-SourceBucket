package security

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/domain"
)

func TestEnvRecoveryRevokesSessionsLinksAndNeverStoresPassword(t *testing.T) {
	s, db := testService(t)
	admin, raw := adminActor(t, s)
	ctx := context.Background()
	p, err := s.CreateProject(ctx, admin, domain.Project{Slug: "recovery", Name: "Recovery"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.CreateVersion(ctx, admin, p.ID, domain.Version{Name: "Version", VersionNumber: "1", Filename: "v1.jar"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.PublishVersion(ctx, admin, p.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	link, secret, err := s.CreateSignedLink(ctx, admin, p.ID, v.ID, SignedLinkInput{ExpiresAt: time.Now().Add(time.Hour).Unix(), MaxUses: 2})
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.ResetAdminUser = "RecoveredAdmin"
	s.cfg.ResetAdminPass = "new-emergency-password-123"
	restarted, err := New(db, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !restarted.AdminRecovered() {
		t.Fatal("reset not applied")
	}
	if _, err = restarted.Authenticate(ctx, raw, AuthSession, "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old session survived", err)
	}
	if _, err = restarted.ResolveSignedLink(ctx, secret, "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old session signed link survived", err)
	}
	var hash string
	var revoked int
	if err = db.DB().QueryRow("SELECT password_hash FROM users WHERE id=?", admin.ID).Scan(&hash); err != nil || hash == s.cfg.ResetAdminPass || !VerifyPassword(hash, s.cfg.ResetAdminPass) {
		t.Fatal("plaintext or invalid hash", err)
	}
	if err = db.DB().QueryRow("SELECT revoked FROM signed_links WHERE id=?", link.ID).Scan(&revoked); err != nil || revoked != 1 {
		t.Fatal("session links not explicitly revoked", revoked, err)
	}
	_, newSession, err := restarted.Login(ctx, "RecoveredAdmin", s.cfg.ResetAdminPass, "127.0.0.1", "")
	if err != nil {
		t.Fatal(err)
	}
	// Leaving the override configured is intentionally recurring, not one-shot.
	again, err := New(db, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = again.Authenticate(ctx, newSession, AuthSession, "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("recurring reset not applied", err)
	}
	rows, err := db.DB().Query("SELECT actor,action,resource,ip FROM audits")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var a, b, c, d string
		if err := rows.Scan(&a, &b, &c, &d); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(a+b+c+d, s.cfg.ResetAdminPass) || strings.Contains(a+b+c+d, raw) || strings.Contains(a+b+c+d, newSession) {
			t.Fatal("secret logged")
		}
	}
}
