package server

import (
	"context"
	"net/http"

	"ni-sourcebucket/internal/domain"
)

type CNBSettingsStore interface {
	CNB(context.Context) (domain.CNBConfig, error)
	SaveCNB(context.Context, domain.CNBConfig) error
}

type CNBManager interface {
	CNB() domain.CNBConfig
	SetCNB(domain.CNBConfig) error
	ValidateCNB(context.Context, domain.CNBConfig) (domain.RepositoryInfo, error)
}

func safeCNB(c domain.CNBConfig) map[string]any {
	return map[string]any{"auth_mode": c.AuthMode, "repo": c.Repo, "branch": c.Branch, "token_configured": c.Token != ""}
}

func (s *Server) cnbSettingsRoute(w http.ResponseWriter, r *http.Request) {
	m := s.management
	settings, ok := m.settings.(CNBSettingsStore)
	manager, managerOK := m.github.(CNBManager)
	if !ok || !managerOK {
		fail(w, 503, "CNB storage unavailable")
		return
	}
	if r.URL.Path == "/api/v1/settings/cnb/test" {
		if !method(w, r, http.MethodPost) {
			return
		}
		value, err := settings.CNB(r.Context())
		if err != nil {
			respondError(w, err)
			return
		}
		info, err := manager.ValidateCNB(r.Context(), value)
		if err != nil {
			fail(w, 502, "CNB credentials or private repository validation failed")
			return
		}
		success(w, 200, map[string]any{"ok": true, "repository": info})
		return
	}
	if r.URL.Path != "/api/v1/settings/cnb" {
		fail(w, 404, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		value, err := settings.CNB(r.Context())
		if err != nil {
			respondError(w, err)
			return
		}
		success(w, 200, safeCNB(value))
	case http.MethodPut:
		var input domain.CNBConfig
		if !decodeJSON(w, r, &input) {
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		old, err := settings.CNB(r.Context())
		if err != nil {
			respondError(w, err)
			return
		}
		if input.AuthMode == "" {
			input.AuthMode = old.AuthMode
		}
		if input.Token == "" && input.AuthMode == old.AuthMode {
			input.Token = old.Token
		}
		if input.AuthMode == "none" {
			input = domain.CNBConfig{AuthMode: "none"}
		}
		if err := manager.SetCNB(input); err != nil {
			fail(w, 400, "invalid CNB configuration")
			return
		}
		if err := settings.SaveCNB(r.Context(), input); err != nil {
			_ = manager.SetCNB(old)
			respondError(w, err)
			return
		}
		success(w, 200, safeCNB(input))
	default:
		allowedMethods(w, "GET, PUT")
	}
}
