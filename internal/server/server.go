// Package server owns the authenticated HTTP boundary. It never redirects clients
// to storage providers or exposes storage credentials in API representations.
package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ni-sourcebucket/internal/cloudflare"
	"ni-sourcebucket/internal/config"
)

const sessionCookie = "nsb_session"
const jsonBodyLimit = int64(1 << 20)

type Server struct {
	cfg           *config.Config
	auth          AuthService
	repo          Repository
	blobs         BlobStore
	management    *management
	capabilities  *SecurityAdapter
	loginLimits   *loginLimiter
	mcp           http.Handler
	curseForgeIDs curseForgeIDStore
}

type Option func(*Server)

func WithRepository(repo Repository) Option { return func(s *Server) { s.repo = repo } }
func WithStorage(blobs BlobStore) Option    { return func(s *Server) { s.blobs = blobs } }
func WithCurseForgeIDStore(store curseForgeIDStore) Option {
	return func(s *Server) { s.curseForgeIDs = store }
}

func New(cfg *config.Config, auth AuthService, options ...Option) *Server {
	s := &Server{cfg: cfg, auth: auth, loginLimits: newLoginLimiter(loginAttemptsPerWindow, loginWindow, loginIPCapacity)}
	for _, option := range options {
		option(s)
	}
	s.mcp = s.newMCPHandler()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("CDN-Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	path := r.URL.Path
	if path == "/mcp" {
		s.mcpRoute(w, r)
		return
	}
	rejection := newRESTHTTPWriter(w, r)
	defer rejection.finish()
	w = rejection
	if len(r.URL.RequestURI()) > 4096 {
		fail(w, http.StatusRequestURITooLong, "request URI too long")
		return
	}
	if !validPath(r.URL) {
		fail(w, http.StatusBadRequest, "invalid request path")
		return
	}

	if r.Method == http.MethodTrace || r.Method == http.MethodConnect {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if capabilitiesPath(path) {
		s.capabilitiesRoute(w, r)
		return
	}
	if managementPath(path) {
		s.managementRoute(w, r)
		return
	}
	switch path {
	case "/healthz":
		if method(w, r, http.MethodGet) {
			success(w, http.StatusOK, map[string]bool{"ok": true})
		}
		return
	case "/api/v1/bootstrap/status":
		if method(w, r, http.MethodGet) {
			s.bootstrapStatus(w, r)
		}
		return
	case "/bootstrap", "/api/v1/bootstrap":
		if method(w, r, http.MethodPost) {
			s.bootstrap(w, r)
		}
		return
	case "/api/v1/auth/login":
		if method(w, r, http.MethodPost) {
			s.login(w, r)
		}
		return
	}
	if isCurseForgeNamespace(path) {
		s.curseForgeRoute(w, r)
		return
	}

	if path == "/api/v1/projects" || strings.HasPrefix(path, "/api/v1/projects/") {
		s.projectsRoute(w, r)
		return
	}
	if strings.HasPrefix(path, "/api/v1/uploads/") {
		s.consumeUploadTicket(w, r)
		return
	}
	if strings.HasPrefix(path, "/api/v1/versions/") {
		s.versionsRoute(w, r)
		return
	}
	principal, credentials, ok := s.authorize(w, r, "", "")
	if !ok {
		return
	}
	switch path {
	case "/api/v1/auth/me":
		if method(w, r, http.MethodGet) {
			success(w, http.StatusOK, map[string]any{
				"username":     principal.Name,
				"display_name": principal.DisplayName,
				"avatar":       principal.Avatar,
				"csrf_token":   principal.CSRF,
			})
		}
	case "/api/v1/auth/profile":
		s.profileRoute(w, r, principal, credentials)
	case "/api/v1/auth/avatar":
		s.avatarRoute(w, r, principal, credentials)
	case "/api/v1/auth/logout":
		if !method(w, r, http.MethodPost) {
			return
		}
		if credentials.Session == "" {
			fail(w, http.StatusBadRequest, "browser session required")
			return
		}
		if err := s.auth.Logout(r.Context(), principal, credentials.Session); err != nil {
			respondError(w, err)
			return
		}
		s.setSession(w, r, Session{}, -1)
		success(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		fail(w, http.StatusNotFound, "not found")
	}
}

func (s *Server) bootstrapStatus(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		fail(w, http.StatusServiceUnavailable, "security unavailable")
		return
	}
	initialized, err := s.auth.Initialized(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	success(w, http.StatusOK, map[string]bool{"initialized": initialized, "setup_required": !initialized})
}

func (s *Server) bootstrap(w http.ResponseWriter, r *http.Request) {
	if !s.originAllowed(r, false) {
		fail(w, http.StatusForbidden, "invalid origin")
		return
	}
	var body struct {
		SetupToken string `json:"setup_token"`
		Username   string `json:"username"`
		Password   string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if s.auth == nil {
		fail(w, http.StatusServiceUnavailable, "security unavailable")
		return
	}
	if body.SetupToken == "" {
		body.SetupToken = r.Header.Get("X-Setup-Token")
	}
	if err := s.auth.Bootstrap(r.Context(), body.SetupToken, body.Username, body.Password, clientIP(r)); err != nil {
		respondError(w, err)
		return
	}
	success(w, http.StatusCreated, map[string]bool{"initialized": true})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.originAllowed(r, false) {
		fail(w, http.StatusForbidden, "invalid origin")
		return
	}
	if s.auth == nil {
		fail(w, http.StatusServiceUnavailable, "security unavailable")
		return
	}
	ip := clientIP(r)
	if retry, audit := s.loginLimits.take(ip); retry > 0 {
		if audit {
			s.auditLogin(r.Context(), ip, http.StatusTooManyRequests)
		}
		rateLimited(w, retry)
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	session, err := s.auth.Login(r.Context(), body.Username, body.Password, ip, r.UserAgent())
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			s.auditLogin(r.Context(), ip, http.StatusUnauthorized)
		}
		respondError(w, err)
		return
	}
	s.setSession(w, r, session, int(time.Until(session.ExpiresAt).Seconds()))
	success(w, http.StatusOK, map[string]any{
		"username":     session.Username,
		"display_name": session.DisplayName,
		"avatar":       session.Avatar,
		"csrf_token":   session.CSRF,
		"expires_at":   session.ExpiresAt.Unix(),
	})
}

type profileUpdater interface {
	UpdateProfile(context.Context, Principal, *string, *string) (Principal, error)
}

func (s *Server) profileRoute(w http.ResponseWriter, r *http.Request, principal Principal, credentials Credentials) {
	switch r.Method {
	case http.MethodGet:
		success(w, http.StatusOK, map[string]any{
			"username":     principal.Name,
			"display_name": principal.DisplayName,
			"avatar":       principal.Avatar,
		})
	case http.MethodPut, http.MethodPatch:
		if credentials.Session == "" {
			fail(w, http.StatusForbidden, "browser session required")
			return
		}
		updater, ok := s.auth.(profileUpdater)
		if !ok {
			fail(w, http.StatusServiceUnavailable, "profile updates unavailable")
			return
		}
		var body struct {
			DisplayName *string `json:"display_name"`
			Avatar      *string `json:"avatar"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		updated, err := updater.UpdateProfile(r.Context(), principal, body.DisplayName, body.Avatar)
		if err != nil {
			respondError(w, err)
			return
		}
		success(w, http.StatusOK, map[string]any{
			"username":     updated.Name,
			"display_name": updated.DisplayName,
			"avatar":       updated.Avatar,
		})
	default:
		allowedMethods(w, "GET, PUT, PATCH")
	}
}

func (s *Server) avatarRoute(w http.ResponseWriter, r *http.Request, principal Principal, credentials Credentials) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if principal.Avatar == "" {
			fail(w, http.StatusNotFound, "avatar not set")
			return
		}
		serveDataURLImage(w, r, principal.Avatar, "avatar")
	case http.MethodPost:
		if credentials.Session == "" {
			fail(w, http.StatusForbidden, "browser session required")
			return
		}
		updater, ok := s.auth.(profileUpdater)
		if !ok {
			fail(w, http.StatusServiceUnavailable, "profile updates unavailable")
			return
		}
		dataURL, ok := readUploadedImageDataURL(w, r, "file", "avatar")
		if !ok {
			return
		}
		updated, err := updater.UpdateProfile(r.Context(), principal, nil, &dataURL)
		if err != nil {
			respondError(w, err)
			return
		}
		success(w, http.StatusOK, map[string]any{
			"username":     updated.Name,
			"display_name": updated.DisplayName,
			"avatar":       updated.Avatar,
		})
	case http.MethodDelete:
		if credentials.Session == "" {
			fail(w, http.StatusForbidden, "browser session required")
			return
		}
		updater, ok := s.auth.(profileUpdater)
		if !ok {
			fail(w, http.StatusServiceUnavailable, "profile updates unavailable")
			return
		}
		empty := ""
		updated, err := updater.UpdateProfile(r.Context(), principal, nil, &empty)
		if err != nil {
			respondError(w, err)
			return
		}
		success(w, http.StatusOK, map[string]any{
			"username":     updated.Name,
			"display_name": updated.DisplayName,
			"avatar":       updated.Avatar,
		})
	default:
		allowedMethods(w, "GET, HEAD, POST, DELETE")
	}
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request, action, projectID string) (Principal, Credentials, bool) {
	credentials := Credentials{IP: clientIP(r), Action: action, ProjectID: projectID}
	if c, err := r.Cookie(sessionCookie); err == nil {
		credentials.Session = c.Value
	}
	credentials.APIKey = r.Header.Get("X-API-Key")
	if header := r.Header.Get("Authorization"); header != "" {
		parts := strings.Fields(header)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || credentials.APIKey != "" {
			fail(w, http.StatusUnauthorized, "invalid credentials")
			return Principal{}, credentials, false
		}
		credentials.APIKey = parts[1]
	}
	if credentials.APIKey != "" {
		credentials.Session = ""
	}
	if s.auth == nil || (credentials.APIKey == "" && credentials.Session == "") {
		fail(w, http.StatusUnauthorized, "authentication required")
		return Principal{}, credentials, false
	}
	// Authenticate consumes a token rate slot once per request, not per scope check.
	principal, cached := requestPrincipal(r.Context())
	if !cached {
		var err error
		principal, err = s.auth.Authenticate(r.Context(), credentials)
		if err != nil {
			respondError(w, err)
			return Principal{}, credentials, false
		}
		principal.ip = credentials.IP
	}
	if action != "" {
		if err := s.auth.Authorize(r.Context(), principal, action, projectID, credentials.IP); err != nil {
			respondError(w, err)
			return Principal{}, credentials, false
		}
	}
	if credentials.Session != "" && r.Method != http.MethodGet && r.Method != http.MethodHead {
		token := r.Header.Get("X-CSRF-Token")
		if !s.originAllowed(r, true) || principal.CSRF == "" || subtle.ConstantTimeCompare([]byte(token), []byte(principal.CSRF)) != 1 {
			fail(w, http.StatusForbidden, "CSRF validation failed")
			return Principal{}, credentials, false
		}
	}
	*r = *r.WithContext(context.WithValue(r.Context(), principalContextKey{}, principal))
	return principal, credentials, true
}

func (s *Server) originAllowed(r *http.Request, required bool) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return !required && r.Header.Get("Sec-Fetch-Site") == ""
	}
	if s.cfg == nil {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" {
		return false
	}
	return strings.EqualFold(origin, strings.TrimRight(s.cfg.Runtime().PublicURL, "/"))
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, session Session, maxAge int) {
	secure := r.TLS != nil || cloudflare.IsHTTPS(r)
	if s.cfg != nil {
		secure = secure || strings.HasPrefix(strings.ToLower(s.cfg.Runtime().PublicURL), "https://")
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: session.Token, Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode, Expires: session.ExpiresAt, MaxAge: maxAge})
}

func validPath(u *url.URL) bool {
	if strings.ContainsAny(u.Path, "\\\x00\r\n") || strings.Contains(u.Path, "//") {
		return false
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	// Reject encoded separators and second-stage encoded path traversal.
	lower := strings.ToLower(u.EscapedPath())
	return !strings.Contains(lower, "%2f") && !strings.Contains(lower, "%5c") && !strings.Contains(lower, "%25")
}

func clientIP(r *http.Request) string { return cloudflare.ClientIP(r) }

func method(w http.ResponseWriter, r *http.Request, allowed string) bool {
	if r.Method == allowed {
		return true
	}
	w.Header().Set("Allow", allowed)
	fail(w, http.StatusMethodNotAllowed, "method not allowed")
	return false
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	return decodeJSONLimit(w, r, target, jsonBodyLimit)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, target any, limit int64) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "application/json required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		bodyError(w, err)
		return false
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		bodyError(w, err)
		return false
	}
	return true
}

func bodyError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		fail(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	fail(w, http.StatusBadRequest, "invalid JSON body")
}

func success(w http.ResponseWriter, status int, data any) {
	writeJSON(w, status, map[string]any{"data": data})
}
func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
func respondError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrUnauthorized):
		fail(w, http.StatusUnauthorized, "invalid credentials")
	case errors.Is(err, ErrForbidden):
		fail(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrNotFound):
		fail(w, http.StatusNotFound, "not found")
	case errors.Is(err, ErrConflict):
		fail(w, http.StatusConflict, "resource conflict")
	case errors.Is(err, ErrInvalid):
		fail(w, http.StatusBadRequest, "invalid request")
	case errors.Is(err, ErrRateLimited):
		// Security token buckets reset at the next UTC minute boundary.
		now := time.Now()
		rateLimited(w, now.Truncate(time.Minute).Add(time.Minute).Sub(now))
	case errors.Is(err, context.Canceled):
		fail(w, http.StatusRequestTimeout, "request canceled")
	default:
		fail(w, http.StatusInternalServerError, "internal server error")
	}
}
