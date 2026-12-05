package security

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/database"
)

func TestSignedLinkLiveCreatorConstraintsRejectWithoutConsumption(t *testing.T) {
	for _, test := range []struct {
		name  string
		query string
		ip    string
	}{
		{"empty-projects", "UPDATE api_tokens SET project_ids_json='[]' WHERE id=?", "192.0.2.4"},
		{"different-project", "UPDATE api_tokens SET project_ids_json='[\"other\"]' WHERE id=?", "192.0.2.4"},
		{"no-download", "UPDATE api_tokens SET actions_json='[\"links:write\"]' WHERE id=?", "192.0.2.4"},
		{"no-links-write", "UPDATE api_tokens SET actions_json='[\"download\"]' WHERE id=?", "192.0.2.4"},
		{"changed-ip", "UPDATE api_tokens SET ip_allowlist_json='[\"198.51.100.0/24\"]' WHERE id=?", "192.0.2.4"},
		{"token-revoked", "UPDATE api_tokens SET revoked=1 WHERE id=?", "192.0.2.4"},
		{"consumer-ip", "", "198.51.100.1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, db := testService(t)
			admin, _ := adminActor(t, s)
			project, version := publishedTestVersion(t, s, admin)
			ctx := context.Background()
			token, key, err := s.CreateToken(ctx, admin, TokenInput{Name: "links", Actions: []string{ActionLinksWrite, ActionDownload}, ProjectIDs: []string{project.ID}, IPAllowlist: []string{"192.0.2.0/24"}, RateLimit: 100, ExpiresAt: time.Now().Add(2 * time.Hour).Unix()})
			if err != nil {
				t.Fatal(err)
			}
			actor, err := s.Authenticate(ctx, key, AuthAPIKey, "192.0.2.4")
			if err != nil {
				t.Fatal(err)
			}
			link, raw, err := s.CreateSignedLink(ctx, actor, project.ID, version.ID, SignedLinkInput{ExpiresAt: time.Now().Add(time.Hour).Unix(), MaxUses: 3})
			if err != nil {
				t.Fatal(err)
			}
			if test.query != "" {
				if _, err := db.DB().ExecContext(ctx, test.query, token.ID); err != nil {
					t.Fatal(err)
				}
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					value, err := s.ResolveSignedLink(ctx, raw, test.ip)
					if !errors.Is(err, ErrUnauthorized) || value.ID != "" || strings.Contains(fmt.Sprint(err), key) || strings.Contains(fmt.Sprint(err), raw) {
						t.Error("changed creator capability was accepted or leaked", err)
					}
				}()
			}
			close(start)
			wg.Wait()
			var uses, rate, downloads, audits int
			if err := db.DB().QueryRowContext(ctx, "SELECT uses FROM signed_links WHERE id=?", link.ID).Scan(&uses); err != nil {
				t.Fatal(err)
			}
			if err := db.DB().QueryRowContext(ctx, "SELECT uses FROM rate_buckets WHERE token_id=?", token.ID).Scan(&rate); err != nil {
				t.Fatal(err)
			}
			if err := db.DB().QueryRowContext(ctx, "SELECT downloads FROM versions WHERE id=?", version.ID).Scan(&downloads); err != nil {
				t.Fatal(err)
			}
			if err := db.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM audits WHERE action='link.consume'").Scan(&audits); err != nil {
				t.Fatal(err)
			}
			if uses != 0 || rate != 1 || downloads != 0 || audits != 0 {
				t.Fatalf("denied link consumed state: link=%d rate=%d downloads=%d audit=%d", uses, rate, downloads, audits)
			}
		})
	}
}

func TestSignedLinkCreatorBindingExpiryAndOriginalSecret(t *testing.T) {
	s, db := testService(t)
	ctx := context.Background()
	var clock atomic.Int64
	clock.Store(time.Now().Unix())
	s.now = func() time.Time { return time.Unix(clock.Load(), 0) }
	admin, session := adminActor(t, s)
	project, version := publishedTestVersion(t, s, admin)
	link, raw, err := s.CreateSignedLink(ctx, admin, project.ID, version.ID, SignedLinkInput{ExpiresAt: clock.Load() + 20, MaxUses: 2})
	if err != nil {
		t.Fatal(err)
	}
	_, anotherSession, err := s.Login(ctx, "admin", "secure-password-123", "127.0.0.1", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Authenticate(ctx, anotherSession, AuthSession, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeSignedLink(ctx, other, link.ID); !errors.Is(err, ErrForbidden) {
		t.Fatal("another session revoked a creator-bound link", err)
	}
	parts := strings.Split(raw, ".")
	var stored, creatorHash []byte
	if err := db.DB().QueryRowContext(ctx, "SELECT secret_hash,creator_secret_hash FROM signed_links WHERE id=?", link.ID).Scan(&stored, &creatorHash); err != nil {
		t.Fatal(err)
	}
	secretHash, sessionHash := HashSecret(parts[1]), HashSecret(session)
	if !bytes.Equal(stored, secretHash[:]) || !bytes.Equal(creatorHash, sessionHash[:]) {
		t.Fatal("link/creator did not persist only credential hashes")
	}
	replacement, _, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSignedLink(ctx, signLink(s.signing, link.ID, replacement), "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("new secret with valid signature replaced the original secret", err)
	}
	if _, err := s.ResolveSignedLink(ctx, raw, "127.0.0.1"); err != nil {
		t.Fatal("original link invalidated by failed consume", err)
	}
	clock.Add(20)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.ResolveSignedLink(ctx, raw, "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
				t.Error("expired link accepted", err)
			}
		}()
	}
	wg.Wait()
	var uses int
	if err := db.DB().QueryRowContext(ctx, "SELECT uses FROM signed_links WHERE id=?", link.ID).Scan(&uses); err != nil || uses != 1 {
		t.Fatal("expired concurrent consumes changed quota", uses, err)
	}
	for _, source := range []AuthSource{AuthSession, AuthAPIKey} {
		t.Run(string(source), func(t *testing.T) {
			actor := admin
			expiry := clock.Load() + 30
			if source == AuthAPIKey {
				_, key, err := s.CreateToken(ctx, admin, TokenInput{Name: "expiring", Actions: []string{ActionLinksWrite, ActionDownload}, ProjectIDs: []string{project.ID}, RateLimit: 10, ExpiresAt: expiry})
				if err != nil {
					t.Fatal(err)
				}
				actor, err = s.Authenticate(ctx, key, source, "127.0.0.1")
				if err != nil {
					t.Fatal(err)
				}
			} else if _, err := db.DB().ExecContext(ctx, "UPDATE sessions SET expires_at=? WHERE secret_hash=?", expiry, admin.credential[:]); err != nil {
				t.Fatal(err)
			}
			link, signed, err := s.CreateSignedLink(ctx, actor, project.ID, version.ID, SignedLinkInput{ExpiresAt: expiry, MaxUses: 2})
			if err != nil {
				t.Fatal(err)
			}
			// Shortening a live creator credential must invalidate the longer link.
			query := "UPDATE sessions SET expires_at=? WHERE secret_hash=?"
			if source == AuthAPIKey {
				query = "UPDATE api_tokens SET expires_at=? WHERE secret_hash=?"
			}
			if _, err := db.DB().ExecContext(ctx, query, expiry-1, actor.credential[:]); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ResolveSignedLink(ctx, signed, "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
				t.Fatal("link survived creator expiry reduction", err)
			}
			if err := db.DB().QueryRowContext(ctx, "SELECT uses FROM signed_links WHERE id=?", link.ID).Scan(&uses); err != nil || uses != 0 {
				t.Fatal("expired creator charged uses", uses, err)
			}
		})
	}
}

func TestSignedLinkConcurrentStoresPersistExactUses(t *testing.T) {
	s, db := testService(t)
	admin, _ := adminActor(t, s)
	project, version := publishedTestVersion(t, s, admin)
	ctx := context.Background()
	link, raw, err := s.CreateSignedLink(ctx, admin, project.ID, version.ID, SignedLinkInput{ExpiresAt: time.Now().Add(time.Hour).Unix(), MaxUses: 7})
	if err != nil {
		t.Fatal(err)
	}
	var seq int
	var name, path string
	if err := db.DB().QueryRowContext(ctx, "PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	secondDB, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secondDB.Close() })
	cfg := &config.Config{MasterKey: bytes.Clone(s.master), SigningSecret: bytes.Clone(s.signing)}
	second, err := New(secondDB, cfg)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			consumer := s
			if i%2 == 0 {
				consumer = second
			}
			value, err := consumer.ResolveSignedLink(ctx, raw, "192.0.2.1")
			if err == nil {
				if value.ID != version.ID || value.ProjectID != project.ID {
					t.Error("link returned a different project/version")
				}
				successes.Add(1)
			} else if !errors.Is(err, ErrUnauthorized) {
				t.Error("non-atomic multi-store consume", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if successes.Load() != 7 {
		t.Fatal("cross-store maxuses overrun", successes.Load())
	}
	if err := secondDB.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	var uses, downloads, projectDownloads, audits int
	if err := reopened.DB().QueryRowContext(ctx, "SELECT uses FROM signed_links WHERE id=?", link.ID).Scan(&uses); err != nil {
		t.Fatal(err)
	}
	if err := reopened.DB().QueryRowContext(ctx, "SELECT downloads FROM versions WHERE id=?", version.ID).Scan(&downloads); err != nil {
		t.Fatal(err)
	}
	if err := reopened.DB().QueryRowContext(ctx, "SELECT downloads FROM projects WHERE id=?", project.ID).Scan(&projectDownloads); err != nil {
		t.Fatal(err)
	}
	if err := reopened.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM audits WHERE action='link.consume'").Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if uses != 7 || downloads != 7 || projectDownloads != 7 || audits != 7 {
		t.Fatalf("consume transaction not durable: uses=%d version=%d project=%d audit=%d", uses, downloads, projectDownloads, audits)
	}
}
