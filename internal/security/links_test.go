package security

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ni-sourcebucket/internal/domain"
)

func publishedTestVersion(t *testing.T, s *Service, actor Actor) (domain.Project, domain.Version) {
	t.Helper()
	ctx := context.Background()
	p, err := s.CreateProject(ctx, actor, domain.Project{Slug: "project", Name: "Project"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.CreateVersion(ctx, actor, p.ID, domain.Version{Name: "Version", VersionNumber: "1.0", Size: 7, Storage: domain.StoredObject{Backend: "local", Key: "objects/test"}, Backend: "local"})
	if err != nil {
		t.Fatal(err)
	}
	v, err = s.PublishVersion(ctx, actor, p.ID, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return p, v
}

func TestSignedLinkConcurrentUsesAndCreatorLogout(t *testing.T) {
	s, db := testService(t)
	actor, session := adminActor(t, s)
	p, v := publishedTestVersion(t, s, actor)
	ctx := context.Background()
	if _, _, err := s.CreateSignedLink(ctx, actor, p.ID, v.ID, SignedLinkInput{ExpiresAt: time.Now().Add(25 * time.Hour).Unix(), MaxUses: 1}); !errors.Is(err, ErrForbidden) {
		t.Fatal("link outlived session", err)
	}
	link, raw, err := s.CreateSignedLink(ctx, actor, p.ID, v.ID, SignedLinkInput{ExpiresAt: time.Now().Add(time.Hour).Unix(), MaxUses: 5})
	if err != nil {
		t.Fatal(err)
	}
	if link.URL != "" {
		t.Fatal("raw URL persisted in DTO")
	}
	parts := strings.Split(raw, ".")
	parts[1] = strings.Repeat("A", 43)
	if _, err := s.ResolveSignedLink(ctx, strings.Join(parts, "."), "192.0.2.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("tampered secret accepted", err)
	}
	var successful atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.ResolveSignedLink(ctx, raw, "192.0.2.1")
			if err == nil {
				successful.Add(1)
			} else if !errors.Is(err, ErrUnauthorized) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if successful.Load() != 5 {
		t.Fatal("non-atomic signed link quota", successful.Load())
	}
	var uses int
	if err := db.DB().QueryRow("SELECT uses FROM signed_links WHERE id=?", link.ID).Scan(&uses); err != nil {
		t.Fatal(err)
	}
	if uses != 5 {
		t.Fatal("uses overrun", uses)
	}
	_, active, err := s.CreateSignedLink(ctx, actor, p.ID, v.ID, SignedLinkInput{ExpiresAt: time.Now().Add(time.Hour).Unix(), MaxUses: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Logout(ctx, actor, session); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSignedLink(ctx, active, "192.0.2.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("link bypassed creator logout", err)
	}
}

func TestSignedLinkTokenScopeExpiryIPRateAndRevocation(t *testing.T) {
	s, db := testService(t)
	admin, _ := adminActor(t, s)
	p, v := publishedTestVersion(t, s, admin)
	ctx := context.Background()
	input := TokenInput{Name: "links", Actions: []string{ActionDownload, ActionLinksWrite, ActionLinksRead}, ProjectIDs: []string{p.ID}, IPAllowlist: []string{"192.0.2.0/24"}, RateLimit: 3, ExpiresAt: time.Now().Add(2 * time.Hour).Unix()}
	token, key, err := s.CreateToken(ctx, admin, input)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := s.Authenticate(ctx, key, AuthAPIKey, "192.0.2.4")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateSignedLink(ctx, Actor{ID: admin.ID, Username: admin.Username, Role: "admin"}, p.ID, v.ID, SignedLinkInput{ExpiresAt: time.Now().Add(time.Hour).Unix(), MaxUses: 1}); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("forged creator accepted", err)
	}
	if _, _, err := s.CreateSignedLink(ctx, actor, "other", v.ID, SignedLinkInput{ExpiresAt: time.Now().Add(time.Hour).Unix(), MaxUses: 1}); !errors.Is(err, ErrForbidden) {
		t.Fatal("link escaped token project", err)
	}
	if _, _, err := s.CreateSignedLink(ctx, actor, p.ID, v.ID, SignedLinkInput{ExpiresAt: time.Now().Add(3 * time.Hour).Unix(), MaxUses: 1}); !errors.Is(err, ErrForbidden) {
		t.Fatal("link escaped token expiry", err)
	}
	link, raw, err := s.CreateSignedLink(ctx, actor, p.ID, v.ID, SignedLinkInput{ExpiresAt: time.Now().Add(time.Hour).Unix(), MaxUses: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSignedLink(ctx, raw, "198.51.100.4"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("link escaped IP allowlist", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.ResolveSignedLink(ctx, raw, "192.0.2.5"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ResolveSignedLink(ctx, raw, "192.0.2.5"); !errors.Is(err, ErrRateLimited) {
		t.Fatal("link escaped creator rate", err)
	}
	if _, err := db.DB().Exec("UPDATE api_tokens SET project_ids_json='[]' WHERE id=?", token.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSignedLink(ctx, raw, "192.0.2.5"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("link escaped changed project scope", err)
	}
	if _, err := db.DB().Exec("UPDATE api_tokens SET project_ids_json=? WHERE id=?", `["`+p.ID+`"]`, token.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeSignedLink(ctx, actor, link.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSignedLink(ctx, raw, "192.0.2.5"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("revoked link accepted", err)
	}
	_, raw, err = s.CreateSignedLink(ctx, actor, p.ID, v.ID, SignedLinkInput{ExpiresAt: time.Now().Add(time.Hour).Unix(), MaxUses: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(ctx, admin, token.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSignedLink(ctx, raw, "192.0.2.5"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("link bypassed creator token revoke", err)
	}
}

func TestPermanentTokenDoesNotExtendSignedLinksOrSessions(t *testing.T) {
	s, _ := testService(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	s.now = func() time.Time { return now }
	admin, session := adminActor(t, s)
	project, version := publishedTestVersion(t, s, admin)
	_, key, err := s.CreateToken(ctx, admin, TokenInput{
		Name: "permanent", Actions: []string{ActionDownload, ActionLinksWrite},
		ProjectIDs: []string{project.ID}, RateLimit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	actor, err := s.Authenticate(ctx, key, AuthAPIKey, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateSignedLink(ctx, actor, project.ID, version.ID, SignedLinkInput{MaxUses: 2}); !errors.Is(err, ErrInvalid) {
		t.Fatal("link missing an expiration must be rejected", err)
	}
	deadline := now.Add(time.Minute)
	_, raw, err := s.CreateSignedLink(ctx, actor, project.ID, version.ID, SignedLinkInput{ExpiresAt: deadline.Unix(), MaxUses: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSignedLink(ctx, raw, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	now = deadline
	if _, err := s.ResolveSignedLink(ctx, raw, "127.0.0.1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("link survived its own deadline", err)
	}
	now = now.AddDate(1, 0, 0)
	if _, err := s.Authenticate(ctx, session, AuthSession, "127.0.0.1"); err == nil {
		t.Fatal("session unexpectedly remained active")
	}
	if _, err := s.Authenticate(ctx, key, AuthAPIKey, "127.0.0.1"); err != nil {
		t.Fatal("permanent token stopped working", err)
	}
}

func TestProjectListsRespectEmptyAndWhitelistedTokenScopes(t *testing.T) {
	s, _ := testService(t)
	admin, _ := adminActor(t, s)
	ctx := context.Background()
	p, _ := publishedTestVersion(t, s, admin)
	if _, err := s.CreateProject(ctx, admin, domain.Project{Slug: "other", Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	for _, scope := range [][]string{{}, {p.ID}, {"*"}} {
		_, raw, err := s.CreateToken(ctx, admin, TokenInput{Name: "read", Actions: []string{ActionProjectsRead, ActionProjectsWrite}, ProjectIDs: scope, RateLimit: 1, ExpiresAt: time.Now().Add(time.Hour).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		actor, err := s.Authenticate(ctx, raw, AuthAPIKey, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		projects, err := s.ListProjects(ctx, actor)
		if len(scope) == 0 {
			if !errors.Is(err, ErrForbidden) {
				t.Fatal("empty scope has no collection permission", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		want := len(scope)
		if len(scope) == 1 && scope[0] == "*" {
			want = 2
		}
		if len(projects) != want {
			t.Fatal("project list leaked outside scope", len(projects), want)
		}
		if len(scope) == 1 && scope[0] != "*" && projects[0].ID != p.ID {
			t.Fatal("wrong project")
		}
		if !contains(scope, "*") {
			if _, err := s.CreateProject(ctx, actor, domain.Project{Slug: "bad", Name: "Bad"}); !errors.Is(err, ErrForbidden) {
				t.Fatal("scoped token created project", err)
			}
		}
		if _, err := s.Authenticate(ctx, raw, AuthAPIKey, "127.0.0.1"); !errors.Is(err, ErrRateLimited) {
			t.Fatal("quota not charged exactly once", err)
		}
	}
}
