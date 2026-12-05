package server

import (
	"net/http"
	"net/url"
	"strings"

	"ni-sourcebucket/internal/security"
)

func WithCapabilities(adapter *SecurityAdapter) Option {
	return func(s *Server) { s.capabilities = adapter }
}

func (s *Server) capabilitiesRoute(w http.ResponseWriter, r *http.Request) {
	adapter := s.capabilities
	if strings.HasPrefix(r.URL.Path, "/api/v1/downloads/") {
		if !method(w, r, http.MethodGet) {
			return
		}
		if adapter == nil {
			fail(w, 503, "security unavailable")
			return
		}
		raw := strings.TrimPrefix(r.URL.Path, "/api/v1/downloads/")
		if len(raw) > 1024 || strings.Contains(raw, "/") {
			fail(w, 400, "invalid signed link")
			return
		}
		version, err := adapter.service.ResolveSignedLink(r.Context(), raw, clientIP(r))
		if err != nil {
			respondError(w, securityError(err))
			return
		}
		// ResolveSignedLink already atomically consumes usage and records download.
		s.streamVersion(w, r, version, false)
		return
	}
	if _, _, ok := s.authorize(w, r, "", ""); !ok {
		return
	}
	if adapter == nil {
		fail(w, 503, "security unavailable")
		return
	}
	actor, err := actorFromContext(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	path := r.URL.Path
	switch {
	case path == "/api/v1/tokens":
		switch r.Method {
		case http.MethodGet:
			value, err := adapter.service.ListTokens(r.Context(), actor)
			if err != nil {
				respondError(w, securityError(err))
				return
			}
			success(w, 200, value)
		case http.MethodPost:
			var input security.TokenInput
			if !decodeJSON(w, r, &input) {
				return
			}
			value, raw, err := adapter.service.CreateToken(r.Context(), actor, input)
			if err != nil {
				respondError(w, securityError(err))
				return
			}
			success(w, 201, map[string]any{"token": value, "secret": raw})
		default:
			allowedMethods(w, "GET, POST")
		}
	case strings.HasPrefix(path, "/api/v1/tokens/"):
		if !method(w, r, http.MethodDelete) {
			return
		}
		id := strings.TrimPrefix(path, "/api/v1/tokens/")
		if !identifier.MatchString(id) {
			fail(w, 400, "invalid token ID")
			return
		}
		if err := adapter.service.RevokeToken(r.Context(), actor, id); err != nil {
			respondError(w, securityError(err))
			return
		}
		success(w, 200, map[string]bool{"revoked": true})
	case path == "/api/v1/signed-links":
		switch r.Method {
		case http.MethodGet:
			versionID := r.URL.Query().Get("version_id")
			projectID := r.URL.Query().Get("project_id")
			if !identifier.MatchString(versionID) {
				fail(w, 400, "version_id required")
				return
			}
			version, err := adapter.store.GetVersion(r.Context(), versionID)
			if err != nil {
				respondError(w, securityError(err))
				return
			}
			if projectID != "" && projectID != version.ProjectID {
				fail(w, 404, "not found")
				return
			}
			value, err := adapter.service.ListSignedLinks(r.Context(), actor, version.ProjectID, version.ID)
			if err != nil {
				respondError(w, securityError(err))
				return
			}
			success(w, 200, value)
		case http.MethodPost:
			var input struct {
				ProjectID string `json:"project_id"`
				VersionID string `json:"version_id"`
				ExpiresAt int64  `json:"expires_at"`
				MaxUses   int    `json:"max_uses"`
			}
			if !decodeJSON(w, r, &input) {
				return
			}
			if !identifier.MatchString(input.VersionID) || !identifier.MatchString(input.ProjectID) {
				fail(w, 400, "project_id and version_id required")
				return
			}
			value, raw, err := adapter.service.CreateSignedLink(r.Context(), actor, input.ProjectID, input.VersionID, security.SignedLinkInput{ExpiresAt: input.ExpiresAt, MaxUses: input.MaxUses})
			if err != nil {
				respondError(w, securityError(err))
				return
			}
			if s.cfg != nil {
				value.URL = strings.TrimRight(s.cfg.Runtime().PublicURL, "/") + "/api/v1/downloads/" + url.PathEscape(raw)
			}
			success(w, 201, value)
		default:
			allowedMethods(w, "GET, POST")
		}
	case strings.HasPrefix(path, "/api/v1/signed-links/"):
		if !method(w, r, http.MethodDelete) {
			return
		}
		id := strings.TrimPrefix(path, "/api/v1/signed-links/")
		if !identifier.MatchString(id) {
			fail(w, 400, "invalid signed link ID")
			return
		}
		if err := adapter.service.RevokeSignedLink(r.Context(), actor, id); err != nil {
			respondError(w, securityError(err))
			return
		}
		success(w, 200, map[string]bool{"revoked": true})
	default:
		fail(w, 404, "not found")
	}
}

func capabilitiesPath(path string) bool {
	return path == "/api/v1/tokens" || strings.HasPrefix(path, "/api/v1/tokens/") || path == "/api/v1/signed-links" || strings.HasPrefix(path, "/api/v1/signed-links/") || strings.HasPrefix(path, "/api/v1/downloads/")
}
