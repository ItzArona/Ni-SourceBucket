package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"ni-sourcebucket/internal/cloudflare"
	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
)

type capturingAuth struct {
	fakeAuth
	authCalls      int
	authorizeCalls int
	ip             string
}

func (a *capturingAuth) Authenticate(ctx context.Context, credentials Credentials) (Principal, error) {
	a.authCalls++
	a.ip = credentials.IP
	return a.fakeAuth.Authenticate(ctx, credentials)
}
func (a *capturingAuth) Authorize(ctx context.Context, principal Principal, action, projectID, ip string) error {
	a.authorizeCalls++
	return nil
}

func TestBoundaryIdentityAndSingleAuthentication(t *testing.T) {
	cfg := &config.Config{PublicURL: "https://bucket.example", TrustedProxies: []string{"127.0.0.1/32"}}
	boundary, err := cloudflare.NewBoundary(cfg.Runtime())
	if err != nil {
		t.Fatal(err)
	}
	auth := &capturingAuth{}
	repo := newMemoryRepo()
	repo.versions["v1"] = domain.Version{ID: "v1", ProjectID: "p1", Size: 4, Filename: "file.jar", Storage: domain.StoredObject{Backend: "local"}}
	s := boundary.Middleware(New(cfg, auth, WithRepository(repo), WithStorage(&trackingBlobs{})))
	r := httptest.NewRequest("GET", "/api/v1/versions/v1/download", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("CF-Connecting-IP", "203.0.113.7")
	r.Header.Set("X-API-Key", "api-secret")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 || auth.ip != "203.0.113.7" || auth.authCalls != 1 || auth.authorizeCalls != 1 {
		t.Fatalf("status=%d auth=%+v body=%s", w.Code, auth, w.Body.String())
	}
}

func TestUntrustedPeerCannotSpoofIdentity(t *testing.T) {
	cfg := &config.Config{PublicURL: "https://bucket.example", TrustedProxies: []string{"127.0.0.1/32"}}
	boundary, err := cloudflare.NewBoundary(cfg.Runtime())
	if err != nil {
		t.Fatal(err)
	}
	auth := &capturingAuth{}
	s := boundary.Middleware(New(cfg, auth))
	r := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	r.RemoteAddr = "192.0.2.7:1234"
	r.Header.Set("CF-Connecting-IP", "203.0.113.7")
	r.Header.Set("X-API-Key", "api-secret")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 || auth.ip != "192.0.2.7" {
		t.Fatal(w.Code, auth.ip)
	}
}

func TestHealthAllowsDirectAndProxiedRequests(t *testing.T) {
	boundary, err := cloudflare.NewBoundary(config.Runtime{TrustedProxies: []string{"127.0.0.1/32"}})
	if err != nil {
		t.Fatal(err)
	}
	s := boundary.Middleware(testServer())
	r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	r.Header.Set("CF-Connecting-IP", "203.0.113.7")
	r.Header.Set("X-Forwarded-Proto", "https")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
