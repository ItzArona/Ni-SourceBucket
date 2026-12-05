package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
)

type fakeAuth struct {
	ready    bool
	loginErr error
}

func (a *fakeAuth) Initialized(context.Context) (bool, error) { return a.ready, nil }
func (a *fakeAuth) Bootstrap(_ context.Context, token, user, password, ip string) error {
	if a.ready {
		return ErrConflict
	}
	if token != "setup-secret" {
		return ErrForbidden
	}
	if user == "" || len(password) < 12 {
		return ErrInvalid
	}
	a.ready = true
	return nil
}
func (a *fakeAuth) Login(_ context.Context, user, password, ip, userAgent string) (Session, error) {
	if a.loginErr != nil {
		return Session{}, a.loginErr
	}
	if !a.ready || user != "admin" || password != "long-password" {
		return Session{}, ErrUnauthorized
	}
	return Session{Token: "session-secret", CSRF: "csrf-secret", Username: user, ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (a *fakeAuth) Authenticate(_ context.Context, c Credentials) (Principal, error) {
	if c.APIKey == "api-secret" {
		return Principal{Name: "token"}, nil
	}
	if c.Session == "session-secret" {
		return Principal{Name: "admin", CSRF: "csrf-secret", Session: true}, nil
	}
	return Principal{}, ErrUnauthorized
}
func (a *fakeAuth) Logout(context.Context, Principal, string) error                    { return nil }
func (a *fakeAuth) Authorize(context.Context, Principal, string, string, string) error { return nil }

func testServer() *Server {
	return New(&config.Config{PublicURL: "https://bucket.example"}, &fakeAuth{ready: true})
}
func request(s http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}
func TestHealthAndDefaultAuthentication(t *testing.T) {
	s := testServer()
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/healthz", 200}, {"POST", "/healthz", 405},
		{"GET", "/api/v1/bootstrap/status", 200}, {"GET", "/api/v1/projects", 401},
		{"GET", "/unknown", 401}, {"TRACE", "/healthz", 405}, {"GET", "/a/../healthz", 400},
	} {
		w := request(s, tc.method, tc.path, "")
		if w.Code != tc.status {
			t.Errorf("%s %s: got %d: %s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if w.Header().Get("Content-Type") != "application/json; charset=utf-8" {
			t.Error("missing JSON envelope")
		}
	}
}
func TestLoginCookieAndCSRF(t *testing.T) {
	s := testServer()
	w := request(s, "POST", "/api/v1/auth/login", `{"username":"admin","password":"long-password"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != "/" {
		t.Fatalf("unsafe cookie: %+v", cookies)
	}
	if strings.Contains(w.Body.String(), "session-secret") {
		t.Fatal("session leaked into JSON")
	}
	for _, tc := range []struct {
		origin, csrf string
		status       int
	}{
		{"", "", 403}, {"https://evil.example", "csrf-secret", 403},
		{"https://bucket.example", "wrong", 403}, {"https://bucket.example", "csrf-secret", 200},
	} {
		r := httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
		r.AddCookie(cookies[0])
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("X-CSRF-Token", tc.csrf)
		out := httptest.NewRecorder()
		s.ServeHTTP(out, r)
		if out.Code != tc.status {
			t.Errorf("origin %q csrf %q: got %d", tc.origin, tc.csrf, out.Code)
		}
	}
}
func TestLoginRejectsForeignOriginAndMalformedBodies(t *testing.T) {
	s := testServer()
	r := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"long-password"}`))
	r.Header.Set("Origin", "https://evil.example")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	for _, body := range []string{`{}`, `{} {}`, `{"unknown":true}`, `{"username":`} {
		out := request(s, "POST", "/api/v1/auth/login", body)
		if out.Code != 400 && out.Code != 401 {
			t.Errorf("accepted malformed login: %s: %d", body, out.Code)
		}
	}
	out := request(s, "POST", "/api/v1/auth/login", `{"username":"`+strings.Repeat("a", int(jsonBodyLimit))+`"}`)
	if out.Code != 413 {
		t.Fatal("body limit", out.Code)
	}
}
func TestBootstrapAndErrorRedaction(t *testing.T) {
	s := New(&config.Config{PublicURL: "http://localhost"}, &fakeAuth{})
	body := `{"setup_token":"setup-secret","username":"admin","password":"long-password"}`
	if w := request(s, "POST", "/bootstrap", body); w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(s, "POST", "/bootstrap", body); w.Code != 409 {
		t.Fatal(w.Code)
	}
	s.auth = &fakeAuth{ready: true, loginErr: errors.New("database password=secret")}
	w := request(s, "POST", "/api/v1/auth/login", `{"username":"admin","password":"long-password"}`)
	if w.Code != 500 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestExplicitAPIKeyDoesNotFallbackToCookie(t *testing.T) {
	s := testServer()
	for _, tc := range []struct {
		key    string
		status int
	}{{"invalid", 401}, {"api-secret", 200}} {
		r := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "session-secret"})
		r.Header.Set("X-API-Key", tc.key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal(tc.key, w.Code)
		}
	}
}
