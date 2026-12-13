package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ni-sourcebucket/internal/database"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
)

func releaseUploadRequest(t *testing.T, f *realFixture, project, filename string, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := m.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := m.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(archiveFixture(t)); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+project+"/versions", &body)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("Origin", f.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", f.csrf)
	r.AddCookie(f.cookie)
	return r
}
func runReleaseRequest(server *Server, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	server.ServeHTTP(w, r)
	return w
}

func TestReleaseDuplicatesBeforeStorageAndProjectScoped(t *testing.T) {
	f := newRealFixture(t)
	p := f.project(t, "duplicates")
	other := f.project(t, "other")
	blobs := &trackingBlobs{}
	f.server.blobs = blobs
	first := runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, "caf\u00e9.JAR", map[string]string{"version_number": " V1.0 ", "mc_versions": "[\"1.21\"]"}))
	if first.Code != 201 {
		t.Fatal(first.Code, first.Body.String())
	}
	var created struct {
		Data domain.Version `json:"data"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Data.VersionNumber != "V1.0" {
		t.Fatal("version not trimmed", created.Data.VersionNumber)
	}
	for _, tc := range []struct{ version, name, code string }{{"v1.0", "different.jar", "VERSION_EXISTS"}, {"V2.0", "CAFE\u0301.jar", "FILENAME_EXISTS"}, {"V1.0", "caf\u00e9.JAR", "VERSION_EXISTS"}} {
		w := runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, tc.name, map[string]string{"version_number": tc.version, "mc_versions": "[\"1.21\"]"}))
		if w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) || !strings.Contains(w.Body.String(), "increment") && !strings.Contains(w.Body.String(), "Increment") {
			t.Fatal(w.Code, w.Body.String())
		}
		if blobs.put != 1 || blobs.delete != 0 {
			t.Fatal("duplicate reached provider or deleted winner", blobs)
		}
	}
	for _, tc := range []struct{ project, version, name string }{{p.ID, "V2.0", "new.jar"}, {other.ID, "v1.0", "caf\u00e9.jar"}} {
		w := runReleaseRequest(f.server, releaseUploadRequest(t, f, tc.project, tc.name, map[string]string{"version_number": tc.version, "mc_versions": "[\"1.21\"]"}))
		if w.Code != 201 {
			t.Fatal("same game version or distinct project blocked", w.Code, w.Body.String())
		}
	}
	if blobs.put != 3 {
		t.Fatal(blobs)
	}
	var reservations int
	if err := f.store.DB().QueryRow("SELECT COUNT(*) FROM release_reservations").Scan(&reservations); err != nil || reservations != 0 {
		t.Fatal("reservation leak", reservations, err)
	}
}

type blockingReleaseBlobs struct {
	entered chan struct{}
	proceed chan struct{}
	puts    atomic.Int32
}

func (b *blockingReleaseBlobs) Put(ctx context.Context, backend, key, name, source, project, version string) (domain.StoredObject, error) {
	b.puts.Add(1)
	b.entered <- struct{}{}
	select {
	case <-b.proceed:
	case <-ctx.Done():
		return domain.StoredObject{}, ctx.Err()
	}
	st, err := os.Stat(source)
	if err != nil {
		return domain.StoredObject{}, err
	}
	return domain.StoredObject{Key: key, Backend: backend, Size: st.Size()}, nil
}
func (b *blockingReleaseBlobs) Open(context.Context, domain.StoredObject) (io.ReadCloser, int64, error) {
	return nil, 0, fmt.Errorf("unused")
}
func (b *blockingReleaseBlobs) SignedURL(context.Context, domain.StoredObject) (string, error) {
	return "", fmt.Errorf("unused signed download")
}
func (b *blockingReleaseBlobs) Delete(context.Context, domain.StoredObject) error { return nil }

func TestConcurrentDuplicateReservationAcrossStoresBeforePut(t *testing.T) {
	f := newRealFixture(t)
	p := f.project(t, "concurrent")
	db, err := database.Open(f.cfg.DataDir + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc, err := security.New(db, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	adapter := NewSecurityAdapter(svc, db, f.cfg)
	blobs := &blockingReleaseBlobs{entered: make(chan struct{}, 1), proceed: make(chan struct{})}
	f.server.blobs = blobs
	second := New(f.cfg, adapter, WithRepository(adapter), WithStorage(blobs))
	req1 := releaseUploadRequest(t, f, p.ID, "one.jar", map[string]string{"version_number": "1"})
	req2 := releaseUploadRequest(t, f, p.ID, "ONE.JAR", map[string]string{"version_number": "2"})
	var wg sync.WaitGroup
	wg.Add(1)
	var first *httptest.ResponseRecorder
	go func() { defer wg.Done(); first = runReleaseRequest(f.server, req1) }()
	select {
	case <-blobs.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("winner never reached storage")
	}
	w := runReleaseRequest(second, req2)
	close(blobs.proceed)
	wg.Wait()
	if w.Code != 409 || !strings.Contains(w.Body.String(), "FILENAME_EXISTS") || first.Code != 201 || blobs.puts.Load() != 1 {
		t.Fatalf("race: winner %d loser %d calls %d %s", first.Code, w.Code, blobs.puts.Load(), w.Body.String())
	}
}

func TestCompatibilityDefaultsEditingAndInputValidation(t *testing.T) {
	f := newRealFixture(t)
	w := f.do("POST", "/api/v1/projects", `{"name":"Compatibility","slug":"compatibility","type":"datapack","mc_versions":["1.20.1"],"loaders":["vanilla"]}`, "", true)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created struct {
		Data domain.Project `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	p := created.Data
	if len(p.MCVersions) != 1 || len(p.Loaders) != 1 || p.AggregateMCVersions == nil {
		t.Fatal("defaults not persisted", p)
	}
	blobs := &trackingBlobs{}
	f.server.blobs = blobs
	for _, fields := range []map[string]string{{"mc_versions": "null"}, {"mc_versions": "[\"\"]"}, {"mc_versions": "[\"1.21\\n\"]"}, {"loaders": "[\"fake-loader\"]"}, {"version_number": strings.Repeat("x", 101)}} {
		w = runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, "invalid.jar", fields))
		if w.Code != 400 {
			t.Fatal("invalid compatibility accepted", fields, w.Code, w.Body.String())
		}
	}
	if blobs.put != 0 {
		t.Fatal("invalid input reached storage")
	}
	w = runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, "valid.jar", map[string]string{"version_number": "2.0", "mc_versions": "[\"1.21.1\"]", "loaders": "[\"fabric\"]"}))
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var release struct {
		Data domain.Version `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &release); err != nil {
		t.Fatal(err)
	}
	_, key := f.token(t, p.ID, []string{security.ActionVersionsWrite}, 100)
	path := "/api/v1/projects/" + p.ID + "/versions/" + release.Data.ID
	w = f.do("PATCH", path, `{"mc_versions":["[1.20,1.22)"],"loaders":[],"changelog":"confirmed manually"}`, key, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"mc_versions":["[1.20,1.22)"]`) || !strings.Contains(w.Body.String(), `"loaders":[]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, body := range []string{`{"version_number":"other"}`, `{"filename":"new.jar"}`, `{"loaders":["unknown"]}`, `{"mc_versions":["<script>"]}`} {
		w = f.do("PATCH", path, body, "", true)
		if w.Code != 400 {
			t.Fatal("invalid release patch", body, w.Code, w.Body.String())
		}
	}
	w = f.do("GET", "/api/v1/projects/"+p.ID, "", "", true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"aggregate_mc_versions":["[1.20,1.22)"]`) || !strings.Contains(w.Body.String(), `"mc_versions":["1.20.1"]`) {
		t.Fatal("defaults confused with aggregates", w.Code, w.Body.String())
	}
}

func TestJSONAndMultipartImageValidationCannotBypass(t *testing.T) {
	f := newRealFixture(t)
	p := f.project(t, "images")
	fake := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nicon"))
	encoded, _ := json.Marshal(fake)
	for _, path := range []string{"/api/v1/projects/" + p.ID, "/api/v1/auth/profile"} {
		field := "icon"
		if strings.Contains(path, "profile") {
			field = "avatar"
		}
		w := f.do("PATCH", path, `{"`+field+`":`+string(encoded)+`}`, "", true)
		if w.Code != 400 {
			t.Fatal("JSON image bypass", w.Code, w.Body.String())
		}
	}
	w := f.do("POST", "/api/v1/projects", `{"name":"Bad","slug":"bad-image","icon":`+string(encoded)+`}`, "", true)
	if w.Code != 400 {
		t.Fatal("JSON create image bypass", w.Code, w.Body.String())
	}
}
