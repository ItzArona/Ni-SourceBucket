package server

import (
	"context"
	"net/http"
	"strings"
	"sync"

	"ni-sourcebucket/internal/cloudflare"
	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
)

// SettingsStore receives the request-scoped actor through context; implementations
// must use the security service rather than saving secrets in cleartext.
type SettingsStore interface {
	Runtime(context.Context) (config.Runtime, error)
	SaveRuntime(context.Context, config.Runtime) error
	GitHub(context.Context) (domain.GitHubConfig, error)
	SaveGitHub(context.Context, domain.GitHubConfig) error
}

type GitHubManager interface {
	GitHub() domain.GitHubConfig
	SetGitHub(domain.GitHubConfig) error
	ValidateGitHub(context.Context, domain.GitHubConfig) (domain.RepositoryInfo, error)
	CreatePrivateRepo(context.Context, domain.GitHubConfig, string) (domain.RepositoryInfo, error)
}

type management struct {
	mu       sync.Mutex
	settings SettingsStore
	github   GitHubManager
	boundary *cloudflare.Boundary
}

func WithManagement(settings SettingsStore, github GitHubManager, boundary *cloudflare.Boundary) Option {
	return func(s *Server) { s.management = &management{settings: settings, github: github, boundary: boundary} }
}

func (s *Server) managementRoute(w http.ResponseWriter, r *http.Request) {
	// Provider names are safe for authenticated publishers; credentials stay admin-only.
	if r.URL.Path == "/api/v1/settings/storage" {
		if _, _, ok := s.authorize(w, r, "", ""); ok {
			s.storageOptions(w, r)
		}
		return
	}
	if _, _, ok := s.authorize(w, r, "settings:manage", ""); !ok {
		return
	}
	if s.management == nil || s.management.settings == nil {
		fail(w, http.StatusServiceUnavailable, "settings unavailable")
		return
	}
	m := s.management
	switch r.URL.Path {
	case "/api/v1/settings/cnb", "/api/v1/settings/cnb/test":
		s.cnbSettingsRoute(w, r)
	case "/api/v1/settings/runtime":
		switch r.Method {
		case http.MethodGet:
			value, err := m.settings.Runtime(r.Context())
			if err != nil {
				respondError(w, err)
				return
			}
			success(w, http.StatusOK, value)
		case http.MethodPut:
			s.saveRuntime(w, r)
		default:
			allowedMethods(w, "GET, PUT")
		}
	case "/api/v1/settings/github":
		switch r.Method {
		case http.MethodGet:
			value, err := m.settings.GitHub(r.Context())
			if err != nil {
				respondError(w, err)
				return
			}
			success(w, http.StatusOK, safeGitHub(value))
		case http.MethodPut:
			s.saveGitHub(w, r)
		default:
			allowedMethods(w, "GET, PUT")
		}
	case "/api/v1/settings/github/test", "/api/v1/settings/github/validate":
		if !method(w, r, http.MethodPost) {
			return
		}
		if m.github == nil {
			fail(w, 503, "GitHub storage unavailable")
			return
		}
		value, err := m.settings.GitHub(r.Context())
		if err != nil {
			respondError(w, err)
			return
		}
		info, err := m.github.ValidateGitHub(r.Context(), value)
		if err != nil {
			fail(w, http.StatusBadGateway, "GitHub credentials or private repository validation failed")
			return
		}
		success(w, 200, map[string]any{"ok": true, "repository": info})
	case "/api/v1/settings/github/repositories":
		if !method(w, r, http.MethodGet) {
			return
		}
		value, err := m.settings.GitHub(r.Context())
		if err != nil {
			respondError(w, err)
			return
		}
		// The storage boundary validates only an explicitly configured private repo;
		// it deliberately exposes no arbitrary provider query or URL endpoint.
		if value.Repo == "" {
			success(w, 200, []domain.RepositoryInfo{})
			return
		}
		if m.github == nil {
			fail(w, 503, "GitHub storage unavailable")
			return
		}
		info, err := m.github.ValidateGitHub(r.Context(), value)
		if err != nil {
			fail(w, 502, "private repository validation failed")
			return
		}
		success(w, 200, []domain.RepositoryInfo{info})
	case "/api/v1/settings/github/repositories/create":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if !identifier.MatchString(body.Name) || m.github == nil {
			fail(w, 400, "valid repository name required")
			return
		}
		value, err := m.settings.GitHub(r.Context())
		if err != nil {
			respondError(w, err)
			return
		}
		info, err := m.github.CreatePrivateRepo(r.Context(), value, body.Name)
		if err != nil {
			fail(w, 502, "private repository creation failed")
			return
		}
		success(w, 201, info)
	default:
		fail(w, 404, "not found")
	}
}

func (s *Server) saveRuntime(w http.ResponseWriter, r *http.Request) {
	var update struct {
		config.Runtime
		CFRequireTunnel     *bool   `json:"cf_require_tunnel"`
		CFAccessRequireMail *bool   `json:"cf_access_require_email"`
		CFAccessTeamDomain  *string `json:"cf_access_team_domain"`
		CFAccessAudience    *string `json:"cf_access_audience"`
		DownloadPriority    *string `json:"download_priority"`
		AutoSync            *string `json:"auto_sync"`
	}
	if !decodeJSON(w, r, &update) {
		return
	}
	m := s.management
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.settings.Runtime(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	input := update.Runtime
	// Older clients know only the basic snapshot. Omission must not disable
	// existing ingress or JWT policies; explicit false/empty values can do so.
	input.CFRequireTunnel = current.CFRequireTunnel
	input.CFAccessRequireMail = current.CFAccessRequireMail
	input.CFAccessTeamDomain = current.CFAccessTeamDomain
	input.CFAccessAudience = current.CFAccessAudience
	if update.CFRequireTunnel != nil {
		input.CFRequireTunnel = *update.CFRequireTunnel
	}
	if update.CFAccessRequireMail != nil {
		input.CFAccessRequireMail = *update.CFAccessRequireMail
	}
	if update.CFAccessTeamDomain != nil {
		input.CFAccessTeamDomain = *update.CFAccessTeamDomain
	}
	if update.CFAccessAudience != nil {
		input.CFAccessAudience = *update.CFAccessAudience
	}
	input.DownloadPriority, input.AutoSync = current.DownloadPriority, current.AutoSync
	if update.DownloadPriority != nil {
		input.DownloadPriority = *update.DownloadPriority
	}
	if update.AutoSync != nil {
		input.AutoSync = *update.AutoSync
	}
	if provider, ok := s.blobs.(backendAvailability); ok && !provider.BackendAvailable(input.DefaultStorage) {
		fail(w, 400, "storage backend is not connected")
		return
	}
	if config.ValidateRuntime(input) != nil {
		fail(w, 400, "invalid runtime configuration")
		return
	}
	if _, err := cloudflare.NewBoundary(input); err != nil {
		fail(w, 400, "invalid boundary configuration")
		return
	}
	if err := m.settings.SaveRuntime(r.Context(), input); err != nil {
		respondError(w, err)
		return
	}
	if m.boundary != nil {
		if err := m.boundary.Update(input); err != nil {
			respondError(w, err)
			return
		}
	}
	if s.cfg != nil {
		s.cfg.ApplyRuntime(input)
	}
	success(w, 200, input)
}

func (s *Server) saveGitHub(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AuthMode       string  `json:"auth_mode"`
		Token          *string `json:"token"`
		Repo           string  `json:"repo"`
		Branch         string  `json:"branch"`
		AppID          string  `json:"app_id"`
		InstallationID string  `json:"installation_id"`
		PrivateKey     *string `json:"private_key"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	m := s.management
	if m.github == nil {
		fail(w, 503, "GitHub storage unavailable")
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.settings.GitHub(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	mode := input.AuthMode
	if mode == "" {
		mode = old.AuthMode
	}
	value := domain.GitHubConfig{AuthMode: mode, Repo: input.Repo, Branch: input.Branch, AppID: input.AppID, InstallationID: input.InstallationID}
	// Match Service.SetGitHub: omitted or blank secrets preserve credentials only
	// in the same mode. Explicit mode="none" is the disconnect/erase operation.
	if mode == old.AuthMode {
		value.Token, value.PrivateKey = old.Token, old.PrivateKey
	}
	if input.Token != nil && *input.Token != "" {
		value.Token = *input.Token
	}
	if input.PrivateKey != nil && *input.PrivateKey != "" {
		value.PrivateKey = *input.PrivateKey
	}
	switch mode {
	case "none":
		value = domain.GitHubConfig{AuthMode: "none"}
	case "pat":
		value.PrivateKey, value.AppID, value.InstallationID = "", "", ""
	case "app":
		value.Token = ""
	}
	if err := m.github.SetGitHub(value); err != nil {
		fail(w, 400, "invalid GitHub configuration")
		return
	}
	if err := m.settings.SaveGitHub(r.Context(), value); err != nil {
		_ = m.github.SetGitHub(old)
		respondError(w, err)
		return
	}
	success(w, 200, safeGitHub(value))
}

func safeGitHub(value domain.GitHubConfig) map[string]any {
	return map[string]any{"auth_mode": value.AuthMode, "repo": value.Repo, "branch": value.Branch, "app_id": value.AppID, "installation_id": value.InstallationID, "token_configured": value.Token != "", "private_key_configured": value.PrivateKey != ""}
}
func managementPath(path string) bool {
	return strings.HasPrefix(path, "/api/v1/settings/")
}
