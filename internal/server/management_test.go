package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
	"ni-sourcebucket/internal/storage"
)

type realSettingsStore struct {
	service *security.Service
	saveErr error
}

func (s *realSettingsStore) Runtime(ctx context.Context) (config.Runtime, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return config.Runtime{}, err
	}
	value, err := s.service.GetRuntime(ctx, actor)
	return value, securityError(err)
}
func (s *realSettingsStore) SaveRuntime(ctx context.Context, value config.Runtime) error {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return err
	}
	return securityError(s.service.UpdateRuntime(ctx, actor, value))
}
func (s *realSettingsStore) GitHub(ctx context.Context) (domain.GitHubConfig, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return domain.GitHubConfig{}, err
	}
	if err := s.service.Authorize(ctx, actor, security.ActionSettingsManage, "", "192.0.2.1"); err != nil {
		return domain.GitHubConfig{}, securityError(err)
	}
	value, err := s.service.GitHubCredentials(ctx)
	return value, securityError(err)
}
func (s *realSettingsStore) SaveGitHub(ctx context.Context, value domain.GitHubConfig) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	actor, err := actorFromContext(ctx)
	if err != nil {
		return err
	}
	return securityError(s.service.SetGitHub(ctx, actor, value))
}

func TestRealGitHubSettingsPreserveSecretsAndDisconnect(t *testing.T) {
	f := newRealFixture(t)
	settings := &realSettingsStore{service: f.security}
	manager := storage.New(f.cfg.StorageDir, f.cfg.MasterKey)
	WithManagement(settings, manager, nil)(f.server)
	for _, body := range []string{
		`{"auth_mode":"pat","token":"ghp_private_test_secret","repo":"owner/private","branch":"main"}`,
		`{"auth_mode":"pat","repo":"owner/second","branch":"main"}`,
		`{"repo":"owner/third","branch":"main","token":""}`,
	} {
		w := f.do("PUT", "/api/v1/settings/github", body, "", true)
		if w.Code != 200 || strings.Contains(w.Body.String(), "ghp_private") || !strings.Contains(w.Body.String(), `"token_configured":true`) {
			t.Fatal("secret redaction/preservation failed", w.Code, w.Body.String())
		}
		persisted, err := f.security.GitHubCredentials(context.Background())
		if err != nil || persisted != manager.GitHub() || persisted.AuthMode != "pat" || persisted.Token != "ghp_private_test_secret" {
			t.Fatal("runtime/persistence split", persisted, manager.GitHub(), err)
		}
	}
	old := manager.GitHub()
	settings.saveErr = errors.New("database secret=must-not-leak")
	w := f.do("PUT", "/api/v1/settings/github", `{"auth_mode":"pat","token":"new-secret","repo":"owner/third"}`, "", true)
	if w.Code != 500 || manager.GitHub() != old || strings.Contains(w.Body.String(), "secret=") {
		t.Fatal("persistence failure did not restore runtime or leaked", w.Code, w.Body.String())
	}
	settings.saveErr = nil
	w = f.do("PUT", "/api/v1/settings/github", `{"auth_mode":"none","repo":"owner/ignored"}`, "", true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"token_configured":false`) {
		t.Fatal(w.Code, w.Body.String())
	}
	persisted, err := f.security.GitHubCredentials(context.Background())
	if err != nil || persisted != (domain.GitHubConfig{AuthMode: "none"}) || manager.GitHub() != persisted {
		t.Fatal("disconnect did not erase consistently", persisted, manager.GitHub(), err)
	}
	w = f.do("GET", "/api/v1/settings/github", "", "", true)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"token":`) || strings.Contains(w.Body.String(), `"private_key":`) {
		t.Fatal("GitHub GET returns secret fields", w.Code, w.Body.String())
	}
	project := f.project(t, "settings-scope")
	_, key := f.token(t, project.ID, []string{security.ActionProjectsRead}, 100)
	if w := f.do("GET", "/api/v1/settings/github", "", key, false); w.Code != 403 {
		t.Fatal("scoped token can read settings", w.Code)
	}
}

func TestRealRuntimeSettingsAndSessionCSRF(t *testing.T) {
	f := newRealFixture(t)
	WithManagement(&realSettingsStore{service: f.security}, nil, nil)(f.server)
	w := f.do("GET", "/api/v1/settings/runtime", "", "", true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"public_url":"https://bucket.example"`) {
		t.Fatal("/api/v1/settings/runtime", w.Code, w.Body.String())
	}
	if w := f.do("GET", "/api/v1/settings/cloudflared", "", "", true); w.Code != 404 {
		t.Fatal("removed cloudflared settings route should return 404", w.Code)
	}
	if w := f.do("GET", "/api/v1/diagnostics/cloudflared", "", "", true); w.Code != 404 {
		t.Fatal("removed cloudflared diagnostics route should return 404", w.Code)
	}
	value := f.cfg.Runtime()
	value.PublicURL = "https://new-bucket.example"
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	w = f.do("PUT", "/api/v1/settings/runtime", string(body), "", true)
	if w.Code != 200 || f.cfg.Runtime().PublicURL != value.PublicURL {
		t.Fatal(w.Code, w.Body.String(), f.cfg.Runtime())
	}
	r := httptest.NewRequest("PUT", "/api/v1/settings/runtime", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://bucket.example")
	r.Header.Set("X-CSRF-Token", f.csrf)
	r.AddCookie(f.cookie)
	w = httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("stale origin accepted after runtime change", w.Code)
	}
	if w := f.do("GET", "/api/v1/settings/runtime", "", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), value.PublicURL) {
		t.Fatal("runtime update did not persist", w.Code, w.Body.String())
	}
}
