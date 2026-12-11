package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/database"
	"ni-sourcebucket/internal/security"
)

var tinyPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
	0xDE, 0x00, 0x00, 0x00, 0x0C, 0x49, 0x44, 0x41,
	0x54, 0x08, 0xD7, 0x63, 0xF8, 0xCF, 0xC0, 0x00,
	0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xDD, 0x8D,
	0xB0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4E,
	0x44, 0xAE, 0x42, 0x60, 0x82,
}

func makeDatapackZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := []struct {
		name string
		data []byte
	}{
		{"pack.mcmeta", []byte(`{"pack":{"pack_format":48,"description":"Cool Datapack"}}`)},
		{"data/cool/function/hello.mcfunction", []byte("say hello\n")},
		{"pack.png", tinyPNG},
	}
	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func multipartUpload(t *testing.T, field, filename string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile(field, filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, writer.FormDataContentType()
}

func TestDatapackProjectIconAndInspect(t *testing.T) {
	f := newRealFixture(t)

	// 1. Inspect datapack archive
	archive := makeDatapackZip(t)
	body, ct := multipartUpload(t, "file", "my-cool-datapack.zip", archive)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/inspect", body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Origin", "https://bucket.example")
	req.Header.Set("X-CSRF-Token", f.csrf)
	req.AddCookie(f.cookie)
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("inspect failed: %d %s", w.Code, w.Body.String())
	}
	var inspectResp struct {
		Data struct {
			Name        string `json:"name"`
			Slug        string `json:"slug"`
			Summary     string `json:"summary"`
			Description string `json:"description"`
			Type        string `json:"type"`
			Icon        string `json:"icon"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &inspectResp); err != nil {
		t.Fatal(err)
	}
	if inspectResp.Data.Type != "datapack" || inspectResp.Data.Summary != "Cool Datapack" || !strings.HasPrefix(inspectResp.Data.Icon, "data:image/png;base64,") || inspectResp.Data.Slug == "" {
		t.Fatalf("unexpected inspect response: %+v", inspectResp.Data)
	}

	// 2. Create datapack project and filter by ?type=datapack
	createBody := `{"slug":"cool-dp","name":"Cool DP","type":"datapack","summary":"desc"}`
	w = f.do(http.MethodPost, "/api/v1/projects", createBody, "", true)
	if w.Code != http.StatusCreated {
		t.Fatalf("create datapack failed: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Data struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Data.Type != "datapack" {
		t.Fatalf("want type=datapack, got %q", created.Data.Type)
	}
	f.project(t, "other-mod")
	w = f.do(http.MethodGet, "/api/v1/projects?type=datapack", "", "", true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"slug":"cool-dp"`) || strings.Contains(w.Body.String(), `"slug":"other-mod"`) {
		t.Fatalf("type filter failed: %d %s", w.Code, w.Body.String())
	}

	// 3. Upload project icon, fetch with ETag / 304, then delete
	iconBody, iconCT := multipartUpload(t, "file", "icon.png", tinyPNG)
	iconReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+created.Data.ID+"/icon", iconBody)
	iconReq.Header.Set("Content-Type", iconCT)
	iconReq.Header.Set("Origin", "https://bucket.example")
	iconReq.Header.Set("X-CSRF-Token", f.csrf)
	iconReq.AddCookie(f.cookie)
	w = httptest.NewRecorder()
	f.server.ServeHTTP(w, iconReq)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data:image/png;base64,") {
		t.Fatalf("icon upload failed: %d %s", w.Code, w.Body.String())
	}

	w = f.do(http.MethodGet, "/api/v1/projects/"+created.Data.ID+"/icon", "", "", true)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("ETag") == "" {
		t.Fatalf("icon get failed: %d ct=%s etag=%s", w.Code, w.Header().Get("Content-Type"), w.Header().Get("ETag"))
	}
	etag := w.Header().Get("ETag")
	condReq := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+created.Data.ID+"/icon", nil)
	condReq.Header.Set("If-None-Match", etag)
	condReq.AddCookie(f.cookie)
	w = httptest.NewRecorder()
	f.server.ServeHTTP(w, condReq)
	if w.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for matching icon ETag, got %d", w.Code)
	}

	w = f.do(http.MethodDelete, "/api/v1/projects/"+created.Data.ID+"/icon", "", "", true)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "data:image/png;base64,") {
		t.Fatalf("icon delete failed: %d %s", w.Code, w.Body.String())
	}
}

func TestAdminProfileDisplayNameAndAvatar(t *testing.T) {
	f := newRealFixture(t)

	// Update display_name while keeping username intact
	w := f.do(http.MethodPatch, "/api/v1/auth/profile", `{"display_name":"Ni Admin"}`, "", true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"username":"admin"`) || !strings.Contains(w.Body.String(), `"display_name":"Ni Admin"`) {
		t.Fatalf("profile patch failed: %d %s", w.Code, w.Body.String())
	}

	// Upload avatar
	avatarBody, avatarCT := multipartUpload(t, "file", "avatar.png", tinyPNG)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/avatar", avatarBody)
	req.Header.Set("Content-Type", avatarCT)
	req.Header.Set("Origin", "https://bucket.example")
	req.Header.Set("X-CSRF-Token", f.csrf)
	req.AddCookie(f.cookie)
	w = httptest.NewRecorder()
	f.server.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data:image/png;base64,") {
		t.Fatalf("avatar upload failed: %d %s", w.Code, w.Body.String())
	}

	// Verify /api/v1/auth/me includes username, display_name, and avatar
	w = f.do(http.MethodGet, "/api/v1/auth/me", "", "", true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"username":"admin"`) || !strings.Contains(w.Body.String(), `"display_name":"Ni Admin"`) || !strings.Contains(w.Body.String(), "data:image/png;base64,") {
		t.Fatalf("/auth/me missing profile fields: %d %s", w.Code, w.Body.String())
	}

	// Serve avatar with ETag
	w = f.do(http.MethodGet, "/api/v1/auth/avatar", "", "", true)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("ETag") == "" {
		t.Fatalf("avatar get failed: %d", w.Code)
	}

	// Delete avatar
	w = f.do(http.MethodDelete, "/api/v1/auth/avatar", "", "", true)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "data:image/png;base64,") {
		t.Fatalf("avatar delete failed: %d %s", w.Code, w.Body.String())
	}
}

func TestEnvAdminRecoveryOverride(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(dir + "/recovery.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := &config.Config{
		DataDir:        dir,
		PublicURL:      "https://bucket.example",
		DefaultStorage: "local",
		TrustedProxies: []string{"127.0.0.1/32"},
		MasterKey:      bytes.Repeat([]byte{1}, 32),
		SigningSecret:  bytes.Repeat([]byte{2}, 32),
		SetupToken:     "setup-token-long-enough-123456",
		InitAdminUser:  "oldadmin",
		InitAdminPass:  "initial-strong-password-123",
	}
	svc1, err := security.New(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, oldSession, err := svc1.Login(t.Context(), "oldadmin", "initial-strong-password-123", "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}

	// Restart with NSB_RESET_ADMIN_USER + NSB_RESET_ADMIN_PASS
	cfg.ResetAdminUser = "recoveredadmin"
	cfg.ResetAdminPass = "brand-new-strong-password-456"
	svc2, err := security.New(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !svc2.AdminRecovered() {
		t.Fatal("expected AdminRecovered() == true")
	}
	// Old session must be revoked
	if _, err := svc2.Authenticate(t.Context(), oldSession, security.AuthSession, "127.0.0.1"); err == nil {
		t.Fatal("old session remained valid after recovery")
	}
	// Old credentials must fail
	if _, _, err := svc2.Login(t.Context(), "oldadmin", "initial-strong-password-123", "127.0.0.1", "test"); err == nil {
		t.Fatal("old credentials still worked after recovery")
	}
	// New credentials must succeed
	user, _, err := svc2.Login(t.Context(), "recoveredadmin", "brand-new-strong-password-456", "127.0.0.1", "test")
	if err != nil || user.Username != "recoveredadmin" {
		t.Fatalf("new credentials failed: user=%+v err=%v", user, err)
	}
}
