package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
)

func TestRealWriteOnlyProjectPatchAndPut(t *testing.T) {
	f := newRealFixture(t)
	project := f.project(t, "write-only")
	private := f.project(t, "other-project")
	_, key := f.token(t, project.ID, []string{security.ActionProjectsWrite}, 100)
	for _, method := range []string{"PATCH", "PUT"} {
		t.Run(method, func(t *testing.T) {
			w := f.do(method, "/api/v1/projects/"+project.ID, `{"summary":"updated","tags":["test"]}`, key, false)
			if w.Code != 200 {
				t.Fatal("write scope incorrectly requires read", w.Code, w.Body.String())
			}
			stored, err := f.store.GetProject(context.Background(), project.ID)
			if err != nil || stored.Summary != "updated" || stored.Name != project.Name || stored.Slug != project.Slug || stored.Type != project.Type || len(stored.Tags) != 1 {
				t.Fatal("partial merge lost fields", stored, err)
			}
			for _, path := range []string{"/api/v1/projects", "/api/v1/projects/" + project.ID} {
				if w := f.do("GET", path, "", key, false); w.Code != 403 {
					t.Fatal("write scope granted read", w.Code, w.Body.String())
				}
			}
			w = f.do(method, "/api/v1/projects/"+private.ID, `{"summary":"stolen"}`, key, false)
			if w.Code != 403 || strings.Contains(w.Body.String(), private.Name) {
				t.Fatal("whitelist bypass or data leak", w.Code, w.Body.String())
			}
			for _, body := range []string{`{"slug":"../escape"}`, `{"name":""}`, `{"owner_id":"injected"}`, `{"id":"injected"}`, `{"downloads":100}`, `{"storage":{"key":"leaked"}}`} {
				if w := f.do(method, "/api/v1/projects/"+project.ID, body, key, false); w.Code != 400 {
					t.Fatal("invalid or immutable field accepted", body, w.Code, w.Body.String())
				}
			}
		})
	}
	var updates int
	if err := f.store.DB().QueryRow("SELECT COUNT(*) FROM audits WHERE action='project.update' AND resource=?", project.ID).Scan(&updates); err != nil || updates != 2 {
		t.Fatal("write bypassed service audit", updates, err)
	}
	var owner string
	if err := f.store.DB().QueryRow("SELECT owner_id FROM projects WHERE id=?", project.ID).Scan(&owner); err != nil || owner != f.admin.ID {
		t.Fatal("owner changed", owner, err)
	}
	_, readOnly := f.token(t, project.ID, []string{security.ActionProjectsRead}, 100)
	if w := f.do("PATCH", "/api/v1/projects/"+project.ID, `{"name":"forbidden"}`, readOnly, false); w.Code != 403 {
		t.Fatal("read-only updated project", w.Code)
	}
	_, once := f.token(t, project.ID, []string{security.ActionProjectsWrite}, 1)
	if w := f.do("PATCH", "/api/v1/projects/"+project.ID, `{"summary":"one slot"}`, once, false); w.Code != 200 {
		t.Fatal("write charged more than one rate slot", w.Code, w.Body.String())
	}
	if w := f.do("PATCH", "/api/v1/projects/"+project.ID, `{"summary":"second"}`, once, false); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("rate limit not enforced", w.Code, w.Header())
	}
}

func TestRealLoginRateLimitAndSecretFreeAudit(t *testing.T) {
	f := newRealFixture(t)
	now := time.Unix(1700000000, 0)
	f.server.loginLimits = newLoginLimiter(loginAttemptsPerWindow, loginWindow, loginIPCapacity)
	f.server.loginLimits.now = func() time.Time { return now }
	for i := 0; i < loginAttemptsPerWindow; i++ {
		user := "admin"
		if i%2 != 0 {
			user = "nonexistent-secret-username"
		}
		w := f.do("POST", "/api/v1/auth/login", `{"username":"`+user+`","password":"never-record-this-password"}`, "", false)
		if w.Code != 401 || w.Body.String() != "{\"error\":\"invalid credentials\"}\n" {
			t.Fatal("login enumeration or unexpected failure", w.Code, w.Body.String())
		}
	}
	for i := 0; i < 5; i++ {
		w := f.do("POST", "/api/v1/auth/login", `{"username":"admin","password":"correct-long-password"}`, "", false)
		if w.Code != 429 || w.Header().Get("Retry-After") != "60" || len(w.Result().Cookies()) != 0 {
			t.Fatal("rate-limited login reached password verifier", w.Code, w.Header())
		}
	}
	audits, err := f.security.ListAudit(context.Background(), f.admin, 100)
	if err != nil {
		t.Fatal(err)
	}
	failures, limited := 0, 0
	for _, audit := range audits {
		if audit.Action == "login.failure" {
			failures++
			if audit.Status != 401 || audit.Actor != "anonymous" || audit.IP != "192.0.2.1" {
				t.Fatal("wrong failure audit", audit)
			}
		}
		if audit.Action == "login.rate_limit" {
			limited++
			if audit.Status != 429 {
				t.Fatal(audit)
			}
		}
		encoded, _ := json.Marshal(audit)
		if strings.Contains(string(encoded), "never-record") || strings.Contains(string(encoded), "nonexistent-secret") || strings.Contains(string(encoded), f.cookie.Value) {
			t.Fatal("credential or user input leaked in audit", string(encoded))
		}
	}
	if failures != loginAttemptsPerWindow || limited != 1 {
		t.Fatal("missing audit or no rate-limit debounce", failures, limited)
	}
	now = now.Add(time.Minute)
	if w := f.do("POST", "/api/v1/auth/login", `{"username":"admin","password":"correct-long-password"}`, "", false); w.Code != 200 {
		t.Fatal("window recovery failed", w.Code, w.Body.String())
	}
}

func TestCookieSecureUsesTLSOrConfiguredPublicURL(t *testing.T) {
	for _, tc := range []struct {
		publicURL, target string
		secure            bool
	}{
		{"http://bucket.example", "http://bucket.example/", false},
		{"https://bucket.example", "http://bucket.example/", true},
		{"http://bucket.example", "https://bucket.example/", true},
	} {
		s := New(&config.Config{PublicURL: tc.publicURL}, &fakeAuth{ready: true})
		r := httptest.NewRequest("GET", tc.target, nil)
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("Forwarded", "proto=https")
		for _, maxAge := range []int{3600, -1} {
			w := httptest.NewRecorder()
			s.setSession(w, r, Session{Token: "secret"}, maxAge)
			cookie := w.Result().Cookies()[0]
			if cookie.Secure != tc.secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || cookie.MaxAge != maxAge {
				t.Fatal(tc, cookie)
			}
		}
	}
}

func TestRealRoutesDefaultDenyAndMethodErrors(t *testing.T) {
	f := newRealFixture(t)
	for _, path := range []string{"/api/v1/not-a-route", "/api/v1/projects/p1/unknown", "/api/v1/versions/v1/unknown", "/api/v1/settings/runtime", "/api/v1/tokens", "/api/v1/signed-links"} {
		if w := f.do("GET", path, "", "", false); w.Code != 401 {
			t.Fatal("anonymous API route leaked", path, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		method, path, allow string
	}{
		{"POST", "/api/v1/auth/me", "GET"},
		{"GET", "/api/v1/auth/logout", "POST"},
		{"DELETE", "/api/v1/auth/login", "POST"},
		{"PATCH", "/api/v1/tokens", "GET, POST"},
	} {
		w := f.do(tc.method, tc.path, `{}`, "", true)
		if w.Code != 405 || w.Header().Get("Allow") != tc.allow {
			t.Fatal(tc, w.Code, w.Header())
		}
	}
	if w := f.do("GET", "/api/v1/not-a-route", "", "", true); w.Code != 404 || w.Body.String() != "{\"error\":\"not found\"}\n" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func uploadRealVersion(t *testing.T, f *realFixture, projectID, key string) domain.Version {
	t.Helper()
	r := uploadRequest(t, "/api/v1/projects/"+projectID+"/versions", "mod.jar", archiveFixture(t))
	r.Header.Set("X-API-Key", key)
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatal("write-only upload rejected", w.Code, w.Body.String())
	}
	var response struct {
		Data domain.Version `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.Data
}

func TestRealVersionWriteDownloadAndSignedLinkEntitlements(t *testing.T) {
	f := newRealFixture(t)
	project := f.project(t, "version-write-only")
	_, writer := f.token(t, project.ID, []string{security.ActionVersionsWrite}, 100)
	version := uploadRealVersion(t, f, project.ID, writer)
	for i := 0; i < 2; i++ {
		w := f.do("POST", "/api/v1/projects/"+project.ID+"/versions/"+version.ID+"/publish", `{}`, writer, false)
		if w.Code != 200 || strings.Contains(w.Body.String(), `"storage"`) || strings.Contains(w.Body.String(), `"key"`) {
			t.Fatal("idempotent write-only publish failed or storage leaked", w.Code, w.Body.String())
		}
	}
	if w := f.do("GET", "/api/v1/versions/"+version.ID, "", writer, false); w.Code != 403 {
		t.Fatal("version write granted metadata read", w.Code)
	}
	_, downloader := f.token(t, project.ID, []string{security.ActionDownload}, 100)
	if w := f.do("GET", "/api/v1/versions/"+version.ID+"/download", "", downloader, false); w.Code != 200 || w.Header().Get("Location") != "" {
		t.Fatal("download-only requires read", w.Code, w.Body.String())
	}
	input := `{"project_id":"` + project.ID + `","version_id":"` + version.ID + `","expires_at":` + timeInt(time.Now().Add(10*time.Minute).Unix()) + `,"max_uses":3}`
	for _, actions := range [][]string{{security.ActionLinksWrite}, {security.ActionDownload}} {
		_, key := f.token(t, project.ID, actions, 100)
		if w := f.do("POST", "/api/v1/signed-links", input, key, false); w.Code != 403 {
			t.Fatal("link issue missing required entitlement", actions, w.Code)
		}
	}
	token, issuer := f.token(t, project.ID, []string{security.ActionLinksWrite, security.ActionDownload}, 100)
	w := f.do("POST", "/api/v1/signed-links", input, issuer, false)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var response struct {
		Data domain.SignedLink `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(response.Data.URL)
	if err != nil || u.Host != "bucket.example" {
		t.Fatal(response.Data.URL, err)
	}
	if w := f.do("GET", u.RequestURI(), "", "", false); w.Code != 200 || w.Header().Get("Location") != "" {
		t.Fatal("valid capability requires cookie/API key", w.Code, w.Body.String())
	}
	if w := f.do("DELETE", "/api/v1/tokens/"+token.ID, "", "", true); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := f.do("GET", u.RequestURI(), "", "", false); w.Code != 401 {
		t.Fatal("revoked issuer's public link still resolves", w.Code)
	}
	if _, err := f.store.DB().Exec("UPDATE versions SET published=0 WHERE id=?", version.ID); err != nil {
		t.Fatal(err)
	}
	if w := f.do("GET", "/api/v1/versions/"+version.ID+"/download", "", downloader, false); w.Code != 404 {
		t.Fatal("draft download allowed", w.Code)
	}
}

func TestRealDraftRecoveryPublishesExistingBlob(t *testing.T) {
	f := newRealFixture(t)
	project := f.project(t, "draft-recovery")
	_, writer := f.token(t, project.ID, []string{security.ActionVersionsWrite}, 100)
	_, downloader := f.token(t, project.ID, []string{security.ActionDownload}, 100)
	version := uploadRealVersion(t, f, project.ID, writer)
	before, err := f.store.GetVersion(context.Background(), version.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DB().Exec("UPDATE versions SET published=0 WHERE id=?", version.ID); err != nil {
		t.Fatal(err)
	}
	if w := f.do("GET", "/api/v1/versions/"+version.ID+"/download", "", downloader, false); w.Code != 404 {
		t.Fatal("draft download allowed", w.Code)
	}
	for i := 0; i < 2; i++ {
		if w := f.do("POST", "/api/v1/projects/"+project.ID+"/versions/"+version.ID+"/publish", `{}`, writer, false); w.Code != 200 {
			t.Fatal("draft recovery/idempotent publish failed", w.Code, w.Body.String())
		}
	}
	if err := f.store.IsPublishedVersion(context.Background(), project.ID, version.ID); err != nil {
		t.Fatal("HTTP publish returned success without publishing", err)
	}
	after, err := f.store.GetVersion(context.Background(), version.ID)
	if err != nil || !reflect.DeepEqual(after.Storage, before.Storage) {
		t.Fatal("publish recreated the blob", after.Storage, before.Storage, err)
	}
	if w := f.do("GET", "/api/v1/versions/"+version.ID+"/download", "", downloader, false); w.Code != 200 || w.Header().Get("Location") != "" {
		t.Fatal("published draft cannot download", w.Code, w.Body.String())
	}
	var count int
	if err := f.store.DB().QueryRow("SELECT COUNT(*) FROM audits WHERE action='version.publish' AND resource=?", version.ID).Scan(&count); err != nil || count != 3 {
		t.Fatal("publish bypassed service audit", count, err)
	}
}

func TestMalformedLoginIsRateLimitedBeforeDecoding(t *testing.T) {
	s := testServer()
	for i := 0; i < loginAttemptsPerWindow; i++ {
		if w := request(s, "POST", "/api/v1/auth/login", `{"username":`); w.Code != 400 {
			t.Fatal(i, w.Code)
		}
	}
	if w := request(s, "POST", "/api/v1/auth/login", `{"username":`); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("malformed body bypassed login limiter", w.Code, w.Header())
	}
}

func TestUnknownVersionPathAndMethodNeverResolveMetadata(t *testing.T) {
	repo := newMemoryRepo()
	repo.versions["v1"] = domain.Version{ID: "v1", ProjectID: "private", Filename: "secret.jar", Size: 4}
	auth := &capturingAuth{}
	blobs := &trackingBlobs{}
	s := New(&config.Config{PublicURL: "https://bucket.example"}, auth, WithRepository(repo), WithStorage(blobs))
	for _, tc := range []struct {
		method, path, allow string
		status              int
	}{
		{"GET", "/api/v1/versions/v1/unknown", "", 404},
		{"GET", "/api/v1/projects/private/versions/v1/unknown", "", 404},
		{"DELETE", "/api/v1/versions/v1/download", "GET", 405},
		{"DELETE", "/api/v1/projects/private/versions/v1/download", "GET", 405},
		{"GET", "/api/v1/projects/private/versions/v1/publish", "POST", 405},
	} {
		w := authenticatedRequest(s, tc.method, tc.path, `{}`)
		if w.Code != tc.status || w.Header().Get("Allow") != tc.allow || strings.Contains(w.Body.String(), "secret.jar") {
			t.Fatal(tc, w.Code, w.Header(), w.Body.String())
		}
	}
	if auth.authorizeCalls != 0 || blobs.open != 0 || blobs.delete != 0 {
		t.Fatal("unknown route/wrong method resolved a content action", auth.authorizeCalls, blobs)
	}
}
