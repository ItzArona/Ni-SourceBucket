package server

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ni-sourcebucket/internal/config"
)

const (
	SessionCookieName = "nsb_session"
	jsonBodyLimit     = int64(1 << 20)
	multipartOverhead = int64(1 << 20)
	requestTimeout    = 5 * time.Minute
)

type Server struct {
	cfg        *config.Config
	service    Service
	blobs      BlobStore
	options    Options
	handler    http.Handler
	settingsMu sync.Mutex
}

type requestIdentity struct {
	actor      Actor
	credential Credential
	ip         string
}

type identityKey struct{}

func New(cfg *config.Config, service Service, blobs BlobStore, options Options) (*Server, error) {
	if cfg == nil || service == nil || blobs == nil || cfg.MaxUploadBytes <= 0 || cfg.MaxUploadBytes > 2<<30 {
		return nil, errors.New("invalid server dependencies")
	}
	if err := config.ValidateRuntime(cfg.Runtime()); err != nil {
		return nil, errors.New("invalid runtime configuration")
	}
	s := &Server{cfg: cfg, service: service, blobs: blobs, options: options}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /api/v1/bootstrap/status", s.bootstrapStatus)
	mux.HandleFunc("POST /api/v1/bootstrap", s.bootstrap)
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
	mux.HandleFunc("GET /api/v1/auth/me", s.me)
	mux.HandleFunc("GET /api/v1/projects", s.listProjects)
	mux.HandleFunc("POST /api/v1/projects", s.createProject)
	mux.HandleFunc("GET /api/v1/projects/{projectID}", s.getProject)
	mux.HandleFunc("PUT /api/v1/projects/{projectID}", s.updateProject)
	mux.HandleFunc("PATCH /api/v1/projects/{projectID}", s.updateProject)
	mux.HandleFunc("DELETE /api/v1/projects/{projectID}", s.deleteProject)
	mux.HandleFunc("GET /api/v1/projects/{projectID}/versions", s.listVersions)
	mux.HandleFunc("POST /api/v1/projects/{projectID}/versions", s.uploadVersion)
	mux.HandleFunc("GET /api/v1/projects/{projectID}/versions/{versionID}", s.getVersion)
	mux.HandleFunc("POST /api/v1/projects/{projectID}/versions/{versionID}/publish", s.publishVersion)
	mux.HandleFunc("DELETE /api/v1/projects/{projectID}/versions/{versionID}", s.deleteVersion)
	mux.HandleFunc("GET /api/v1/projects/{projectID}/versions/{versionID}/download", s.downloadVersion)
	mux.HandleFunc("GET /api/v1/tokens", s.listTokens)
	mux.HandleFunc("POST /api/v1/tokens", s.createToken)
	mux.HandleFunc("DELETE /api/v1/tokens/{tokenID}", s.revokeToken)
	mux.HandleFunc("GET /api/v1/signed-links", s.listSignedLinks)
	mux.HandleFunc("POST /api/v1/signed-links", s.createSignedLink)
	mux.HandleFunc("GET /api/v1/signed-links/{linkToken}/download", s.downloadSignedLink)
	mux.HandleFunc("DELETE /api/v1/signed-links/{linkID}", s.revokeSignedLink)
	mux.HandleFunc("GET /api/v1/settings/github", s.getGitHub)
	mux.HandleFunc("PUT /api/v1/settings/github", s.putGitHub)
	mux.HandleFunc("GET /api/v1/settings/cloudflared", s.getRuntime)
	mux.HandleFunc("PUT /api/v1/settings/cloudflared", s.putRuntime)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { writeError(w, http.StatusNotFound, "not found") })
	var h http.Handler = s.authenticate(mux)
	if options.Boundary != nil {
		h = options.Boundary.Middleware(h)
	}
	h = http.TimeoutHandler(h, requestTimeout, `{"error":"request timed out"}`)
	s.handler = s.safeguards(h)
	return s, nil
}

func (s *Server) Handler() http.Handler { return s.handler }

// HTTPServer supplies network deadlines without taking ownership of the listener.
func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Addr:              net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port)),
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       requestTimeout,
		WriteTimeout:      requestTimeout + 15*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
}

func (s *Server) safeguards(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		runtime := s.cfg.Runtime()
		if strings.HasPrefix(runtime.PublicURL, "https://") {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(origin, runtime.PublicURL) {
			writeError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			writeError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		if r.Method == http.MethodOptions {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		limit := jsonBodyLimit
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/projects/") && strings.HasSuffix(r.URL.Path, "/versions") {
			limit = s.cfg.MaxUploadBytes + multipartOverhead
		}
		if r.ContentLength > limit {
			writeError(w, http.StatusRequestEntityTooLarge, "request too large")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		defer func() {
			if recover() != nil {
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(origin, publicURL string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	p, err := url.Parse(publicURL)
	if err != nil {
		return false
	}
	port := func(v *url.URL) string {
		if v.Port() != "" {
			return v.Port()
		}
		if v.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(u.Scheme, p.Scheme) && strings.EqualFold(u.Hostname(), p.Hostname()) && port(u) == port(p)
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := remoteIP(r)
		if s.options.ClientIP != nil {
			ip = s.options.ClientIP(r)
		}
		id := requestIdentity{ip: ip}
		if !publicRoute(r) && !signedDownloadRoute(r) {
			credential, err := readCredential(r)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}
			actor, err := s.service.Authenticate(r.Context(), credential, ip)
			if err != nil || actor.ID == "" {
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}
			id.actor, id.credential = actor, credential
		}
		r = r.WithContext(context.WithValue(r.Context(), identityKey{}, id))
		next.ServeHTTP(w, r)
	})
}

func publicRoute(r *http.Request) bool {
	return (r.Method == http.MethodGet && (r.URL.Path == "/healthz" || r.URL.Path == "/api/v1/bootstrap/status")) ||
		(r.Method == http.MethodPost && (r.URL.Path == "/api/v1/auth/login" || r.URL.Path == "/api/v1/bootstrap"))
}

func signedDownloadRoute(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	return len(parts) == 5 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "signed-links" && parts[3] != "" && parts[4] == "download"
}

func readCredential(r *http.Request) (Credential, error) {
	keyValues, authValues := r.Header.Values("X-API-Key"), r.Header.Values("Authorization")
	if len(keyValues) > 1 || len(authValues) > 1 {
		return Credential{}, ErrUnauthenticated
	}
	key := strings.TrimSpace(r.Header.Get("X-API-Key"))
	bearer := ""
	if auth := r.Header.Get("Authorization"); auth != "" {
		parts := strings.Fields(auth)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return Credential{}, ErrUnauthenticated
		}
		bearer = parts[1]
	}
	if key != "" && bearer != "" && key != bearer {
		return Credential{}, ErrUnauthenticated
	}
	if key == "" {
		key = bearer
	}
	if key != "" {
		if len(key) > 4096 {
			return Credential{}, ErrUnauthenticated
		}
		return Credential{Value: key, Kind: "api_key"}, nil
	}
	cookies := r.CookiesNamed(SessionCookieName)
	if len(cookies) != 1 || cookies[0].Value == "" || len(cookies[0].Value) > 4096 {
		return Credential{}, ErrUnauthenticated
	}
	return Credential{Value: cookies[0].Value, Kind: "session"}, nil
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return ""
}

func identity(r *http.Request) requestIdentity {
	id, _ := r.Context().Value(identityKey{}).(requestIdentity)
	return id
}

func (s *Server) allow(w http.ResponseWriter, r *http.Request, action, projectID string) bool {
	id := identity(r)
	if err := s.service.Authorize(r.Context(), id.actor, action, projectID, id.ip); err != nil {
		respondError(w, err)
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "application/json required")
		return false
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		var max *http.MaxBytesError
		if errors.As(err, &max) {
			writeError(w, http.StatusRequestEntityTooLarge, "request too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid JSON request")
		}
		return false
	}
	var extra any
	if err := d.Decode(&extra); !errors.Is(err, ioEOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON request")
		return false
	}
	return true
}

var ioEOF = errors.New("EOF")

func writeData(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func respondError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrUnauthenticated):
		writeError(w, http.StatusUnauthorized, "authentication required")
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, "permission denied")
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, "resource conflict")
	case errors.Is(err, ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid request")
	case errors.Is(err, ErrRateLimited):
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
	case errors.Is(err, ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "service unavailable")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		writeError(w, http.StatusGatewayTimeout, "request timed out")
	default:
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}
