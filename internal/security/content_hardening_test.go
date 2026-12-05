package security

import (
	"context"
	"errors"
	"testing"
	"time"

	"ni-sourcebucket/internal/domain"
)

func TestProjectCollectionAuthorizationMatchesRepositoryScopes(t *testing.T) {
	s, db := testService(t)
	admin, _ := adminActor(t, s)
	ctx := context.Background()
	project, _ := publishedTestVersion(t, s, admin)
	other, err := s.CreateProject(ctx, admin, domain.Project{Slug: "private", Name: "Private"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		scope   []string
		actions []string
		want    int
		denied  bool
	}{
		{"empty", nil, []string{ActionProjectsRead}, 0, true},
		{"whitelist", []string{project.ID}, []string{ActionProjectsRead}, 1, false},
		{"wildcard", []string{"*"}, []string{ActionProjectsRead}, 2, false},
		{"write-only", []string{"*"}, []string{ActionProjectsWrite}, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			token, raw, err := s.CreateToken(ctx, admin, TokenInput{Name: test.name, Actions: test.actions, ProjectIDs: test.scope, RateLimit: 1, ExpiresAt: time.Now().Add(time.Hour).Unix()})
			if err != nil {
				t.Fatal(err)
			}
			actor, err := s.Authenticate(ctx, raw, AuthAPIKey, "127.0.0.1")
			if err != nil {
				t.Fatal(err)
			}
			authErr := s.Authorize(ctx, actor, ActionProjectsRead, "", "127.0.0.1")
			projects, listErr := s.ListProjects(ctx, actor)
			if test.denied {
				if !errors.Is(authErr, ErrForbidden) || !errors.Is(listErr, ErrForbidden) || len(projects) != 0 {
					t.Fatalf("collection authorization differs from list: auth=%v list=%v count=%d", authErr, listErr, len(projects))
				}
			} else {
				if authErr != nil || listErr != nil || len(projects) != test.want {
					t.Fatalf("collection scope mismatch: auth=%v list=%v count=%d", authErr, listErr, len(projects))
				}
				if test.name == "whitelist" {
					if projects[0].ID != project.ID {
						t.Fatal("whitelisted list included another project")
					}
					if _, err := s.GetProject(ctx, actor, other.ID); !errors.Is(err, ErrForbidden) {
						t.Fatal("whitelist escaped via direct lookup", err)
					}
				}
			}
			var uses int
			if err := db.DB().QueryRowContext(ctx, "SELECT uses FROM rate_buckets WHERE token_id=?", token.ID).Scan(&uses); err != nil || uses != 1 {
				t.Fatal("scope checks charged rate more than once", uses, err)
			}
			if err := s.RevokeToken(ctx, admin, token.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ListProjects(ctx, actor); !errors.Is(err, ErrUnauthorized) {
				t.Fatal("cached repository actor survived revocation", err)
			}
		})
	}
}
