package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/database"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
	"ni-sourcebucket/internal/storage"
)

type realFixture struct {
	server   *Server
	cfg      *config.Config
	store    *database.Store
	security *security.Service
	admin    security.Actor
	cookie   *http.Cookie
	csrf     string
}

func newRealFixture(t *testing.T) *realFixture {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{PublicURL: "https://bucket.example", DataDir: dir, StorageDir: filepath.Join(dir, "blobs"), MaxUploadBytes: 1 << 20, DefaultStorage: "local", SetupToken: "setup-token-with-at-least-twenty-bytes", MasterKey: bytes.Repeat([]byte{1}, 32), SigningSecret: bytes.Repeat([]byte{2}, 32)}
	db, err := database.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service, err := security.New(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	adapter := NewSecurityAdapter(service, db, cfg)
	s := New(cfg, adapter, WithRepository(adapter), WithStorage(storage.New(cfg.StorageDir, cfg.MasterKey)), WithCapabilities(adapter))
	f := &realFixture{server: s, cfg: cfg, store: db, security: service}
	boot := f.do("POST", "/api/v1/bootstrap", `{"setup_token":"`+cfg.SetupToken+`","username":"admin","password":"correct-long-password"}`, "", false)
	if boot.Code != 201 {
		t.Fatal(boot.Code, boot.Body.String())
	}
	login := f.do("POST", "/api/v1/auth/login", `{"username":"admin","password":"correct-long-password"}`, "", false)
	if login.Code != 200 {
		t.Fatal(login.Code, login.Body.String())
	}
	f.cookie = login.Result().Cookies()[0]
	var response struct {
		Data struct {
			CSRF string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(login.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	f.csrf = response.Data.CSRF
	f.admin, err = service.Authenticate(context.Background(), f.cookie.Value, security.AuthSession, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *realFixture) do(method, path, body, key string, session bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", f.cfg.Runtime().PublicURL)
	if key != "" {
		r.Header.Set("X-API-Key", key)
	}
	if session && f.cookie != nil {
		r.AddCookie(f.cookie)
		r.Header.Set("X-CSRF-Token", f.csrf)
	}
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	return w
}
func (f *realFixture) project(t *testing.T, name string) domain.Project {
	t.Helper()
	w := f.do("POST", "/api/v1/projects", `{"name":"`+name+`","slug":"`+name+`","type":"mod"}`, "", true)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var response struct {
		Data domain.Project `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.Data
}
func (f *realFixture) token(t *testing.T, projectID string, actions []string, rate int) (domain.Token, string) {
	t.Helper()
	input := security.TokenInput{Name: "scoped", Actions: actions, ProjectIDs: []string{projectID}, RateLimit: rate, ExpiresAt: time.Now().Add(time.Hour).Unix()}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	w := f.do("POST", "/api/v1/tokens", string(body), "", true)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var response struct {
		Data struct {
			Token  domain.Token `json:"token"`
			Secret string       `json:"secret"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.Data.Token, response.Data.Secret
}
func TestRealServiceProjectWhitelistAndRateOnce(t *testing.T) {
	f := newRealFixture(t)
	allowed := f.project(t, "allowed")
	private := f.project(t, "private")
	_, key := f.token(t, allowed.ID, []string{security.ActionProjectsRead}, 10)
	w := f.do("GET", "/api/v1/projects", "", key, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), allowed.ID) || strings.Contains(w.Body.String(), private.ID) {
		t.Fatal("cross-project list leak", w.Code, w.Body.String())
	}
	if w := f.do("GET", "/api/v1/projects/"+private.ID, "", key, false); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, limited := f.token(t, allowed.ID, []string{security.ActionProjectsRead}, 1)
	if w := f.do("GET", "/api/v1/projects/"+allowed.ID, "", limited, false); w.Code != 200 {
		t.Fatal("duplicate rate consumption", w.Code, w.Body.String())
	}
	if w := f.do("GET", "/api/v1/projects/"+allowed.ID, "", limited, false); w.Code != 429 {
		t.Fatal("rate limit not enforced", w.Code, w.Body.String())
	}
}
func TestRealServiceUploadDownloadTokenAndRevocation(t *testing.T) {
	f := newRealFixture(t)
	project := f.project(t, "archive")
	content := archiveFixture(t)
	r := uploadRequest(t, "/api/v1/projects/"+project.ID+"/versions", "mod.jar", content)
	r.Header.Del("X-API-Key")
	r.AddCookie(f.cookie)
	r.Header.Set("Origin", f.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", f.csrf)
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var response struct {
		Data domain.Version `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	version := response.Data
	if err := f.store.IsPublishedVersion(context.Background(), project.ID, version.ID); err != nil {
		t.Fatal("upload not published", err)
	}
	token, key := f.token(t, project.ID, []string{security.ActionDownload}, 1)
	w = f.do("GET", "/api/v1/projects/"+project.ID+"/versions/"+version.ID+"/download", "", key, false)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), content) || w.Header().Get("Location") != "" {
		t.Fatal("not authorized streaming", w.Code, w.Body.String())
	}
	// A second independent key proves download permission never grants metadata.
	_, metadataKey := f.token(t, project.ID, []string{security.ActionDownload}, 10)
	if w := f.do("GET", "/api/v1/versions/"+version.ID, "", metadataKey, false); w.Code != 403 {
		t.Fatal("download-only metadata leak", w.Code, w.Body.String())
	}
	if w := f.do("GET", "/api/v1/projects/"+project.ID+"/versions", "", metadataKey, false); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.do("GET", "/api/v1/versions/"+version.ID+"/download", "", key, false); w.Code != 429 {
		t.Fatal("download consumed rate incorrectly", w.Code, w.Body.String())
	}
	if w := f.do("DELETE", "/api/v1/tokens/"+token.ID, "", "", true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.do("GET", "/api/v1/versions/"+version.ID+"/download", "", key, false); w.Code != 401 {
		t.Fatal("revoked key accepted", w.Code, w.Body.String())
	}
	// The explicit scope is checked even when the version route contains another project.
	if w := f.do("GET", "/api/v1/projects/other/versions/"+version.ID+"/download", "", metadataKey, false); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestRealSignedLinkSingleUseAndSessionCSRF(t *testing.T) {
	f := newRealFixture(t)
	project := f.project(t, "signed")
	r := uploadRequest(t, "/api/v1/projects/"+project.ID+"/versions", "mod.jar", archiveFixture(t))
	r.Header.Del("X-API-Key")
	r.AddCookie(f.cookie)
	r.Header.Set("Origin", f.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", f.csrf)
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var version struct {
		Data domain.Version `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &version)
	body := `{"project_id":"` + project.ID + `","version_id":"` + version.Data.ID + `","expires_at":` + timeInt(time.Now().Add(time.Hour).Unix()) + `,"max_uses":1}`
	w = f.do("POST", "/api/v1/signed-links", body, "", true)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var link struct {
		Data domain.SignedLink `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &link)
	u, err := url.Parse(link.Data.URL)
	if err != nil {
		t.Fatal(err)
	}
	w = f.do("GET", u.RequestURI(), "", "", false)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.do("GET", u.RequestURI(), "", "", false)
	if w.Code != 401 {
		t.Fatal("single-use link reused", w.Code, w.Body.String())
	}
	r = httptest.NewRequest("DELETE", "/api/v1/projects/"+project.ID, nil)
	r.AddCookie(f.cookie)
	r.Header.Set("Origin", f.cfg.PublicURL)
	w = httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("mutation without CSRF", w.Code)
	}
	if w := f.do("POST", "/api/v1/auth/logout", "", "", true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.do("GET", "/api/v1/auth/me", "", "", true); w.Code != 401 {
		t.Fatal("logout session still live", w.Code, w.Body.String())
	}
}
func timeInt(value int64) string { bytes, _ := json.Marshal(value); return string(bytes) }
