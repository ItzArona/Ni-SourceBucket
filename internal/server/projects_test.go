package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/storage"
)

type memoryRepo struct {
	projects   map[string]domain.Project
	versions   map[string]domain.Version
	publishErr error
	downloads  int
}

func newMemoryRepo() *memoryRepo {
	return &memoryRepo{projects: make(map[string]domain.Project), versions: make(map[string]domain.Version)}
}
func (m *memoryRepo) ListProjects(context.Context) ([]domain.Project, error) {
	values := []domain.Project{}
	for _, p := range m.projects {
		values = append(values, p)
	}
	return values, nil
}
func (m *memoryRepo) GetProject(_ context.Context, id string) (domain.Project, error) {
	p, ok := m.projects[id]
	if !ok {
		return p, ErrNotFound
	}
	return p, nil
}
func (m *memoryRepo) CreateProject(_ context.Context, p domain.Project) (domain.Project, error) {
	m.projects[p.ID] = p
	return p, nil
}
func (m *memoryRepo) UpdateProject(_ context.Context, p domain.Project) (domain.Project, error) {
	m.projects[p.ID] = p
	return p, nil
}
func (m *memoryRepo) DeleteProject(_ context.Context, id string) ([]domain.Version, error) {
	if _, ok := m.projects[id]; !ok {
		return nil, ErrNotFound
	}
	delete(m.projects, id)
	versions := []domain.Version{}
	for vid, v := range m.versions {
		if v.ProjectID == id {
			versions = append(versions, v)
			delete(m.versions, vid)
		}
	}
	return versions, nil
}
func (m *memoryRepo) ListVersions(_ context.Context, id string) ([]domain.Version, error) {
	versions := []domain.Version{}
	for _, v := range m.versions {
		if v.ProjectID == id {
			versions = append(versions, v)
		}
	}
	return versions, nil
}
func (m *memoryRepo) GetVersion(_ context.Context, id string) (domain.Version, error) {
	v, ok := m.versions[id]
	if !ok {
		return v, ErrNotFound
	}
	return v, nil
}
func (m *memoryRepo) PublishVersion(_ context.Context, v domain.Version) (domain.Version, error) {
	if m.publishErr != nil {
		return v, m.publishErr
	}
	m.versions[v.ID] = v
	return v, nil
}
func (m *memoryRepo) DeleteVersion(_ context.Context, id string) (domain.Version, error) {
	v, ok := m.versions[id]
	if !ok {
		return v, ErrNotFound
	}
	delete(m.versions, id)
	return v, nil
}
func (m *memoryRepo) RecordDownload(context.Context, string) error { m.downloads++; return nil }

func archiveFixture(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, err := z.Create("fabric.mod.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(`{"id":"testmod","name":"Test Mod","version":"1.2.3","depends":{"minecraft":"1.21"}}`)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func uploadRequest(t *testing.T, path, filename string, content []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	p, err := m.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", path, &body)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("X-API-Key", "api-secret")
	return r
}
func authenticatedRequest(s http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-API-Key", "api-secret")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}
func TestProjectUploadDownloadDeleteRoundTrip(t *testing.T) {
	repo := newMemoryRepo()
	cfg := &config.Config{PublicURL: "https://bucket.example", DataDir: t.TempDir(), MaxUploadBytes: 1 << 20, DefaultStorage: "local"}
	blobs := storage.New(t.TempDir(), bytes.Repeat([]byte{1}, 32))
	s := New(cfg, &fakeAuth{ready: true}, WithRepository(repo), WithStorage(blobs))
	created := authenticatedRequest(s, "POST", "/api/v1/projects", `{"name":"Test","slug":"test","type":"mod"}`)
	if created.Code != 201 {
		t.Fatal(created.Code, created.Body.String())
	}
	var project struct {
		Data domain.Project `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &project); err != nil {
		t.Fatal(err)
	}
	content := archiveFixture(t)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, uploadRequest(t, "/api/v1/projects/"+project.Data.ID+"/versions", "test.jar", content))
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"storage"`) || strings.Contains(w.Body.String(), `"key"`) {
		t.Fatal("storage object leaked", w.Body.String())
	}
	var version struct {
		Data domain.Version `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &version); err != nil {
		t.Fatal(err)
	}
	if version.Data.VersionNumber != "1.2.3" || len(version.Data.SHA512) != 128 {
		t.Fatal(version.Data)
	}
	downloaded := authenticatedRequest(s, "GET", "/api/v1/versions/"+version.Data.ID+"/download", "")
	if downloaded.Code != 200 || !bytes.Equal(downloaded.Body.Bytes(), content) || downloaded.Header().Get("Location") != "" {
		t.Fatal("not a streamed proxy", downloaded.Code, downloaded.Body.String())
	}
	if repo.downloads != 1 {
		t.Fatal("download not counted")
	}
	stored := repo.versions[version.Data.ID].Storage
	deleted := authenticatedRequest(s, "DELETE", "/api/v1/projects/"+project.Data.ID, "")
	if deleted.Code != 200 {
		t.Fatal(deleted.Code, deleted.Body.String())
	}
	if reader, _, err := blobs.Open(context.Background(), stored); err == nil {
		reader.Close()
		t.Fatal("blob left behind")
	}
}

type trackingBlobs struct{ put, delete, open int }

func (b *trackingBlobs) Put(_ context.Context, backend, key, filename, path, project, version string) (domain.StoredObject, error) {
	b.put++
	st, err := os.Stat(path)
	if err != nil {
		return domain.StoredObject{}, err
	}
	return domain.StoredObject{Backend: backend, Key: key, Size: st.Size()}, nil
}
func (b *trackingBlobs) Open(context.Context, domain.StoredObject) (io.ReadCloser, int64, error) {
	b.open++
	return io.NopCloser(strings.NewReader("blob")), 4, nil
}
func (b *trackingBlobs) SignedURL(context.Context, domain.StoredObject) (string, error) {
	return "", ErrInvalid
}
func (b *trackingBlobs) Delete(ctx context.Context, _ domain.StoredObject) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.delete++
	return nil
}
func TestUploadValidationAndPublishCompensation(t *testing.T) {
	repo := newMemoryRepo()
	repo.projects["p1"] = domain.Project{ID: "p1"}
	blobs := &trackingBlobs{}
	s := New(&config.Config{PublicURL: "https://bucket.example", DataDir: t.TempDir(), MaxUploadBytes: 1024, DefaultStorage: "local"}, &fakeAuth{ready: true}, WithRepository(repo), WithStorage(blobs))
	for _, tc := range []struct {
		name    string
		content []byte
		status  int
	}{
		{"../evil.jar", archiveFixture(t), 400}, {"file.exe", archiveFixture(t), 400}, {"invalid.jar", []byte("not ZIP"), 400}, {"big.jar", bytes.Repeat([]byte("a"), 1025), 413},
	} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, uploadRequest(t, "/api/v1/projects/p1/versions", tc.name, tc.content))
		if w.Code != tc.status {
			t.Fatal(tc.name, w.Code, w.Body.String())
		}
	}
	if blobs.put != 0 {
		t.Fatal("invalid archive reached storage")
	}
	repo.publishErr = ErrConflict
	w := httptest.NewRecorder()
	s.ServeHTTP(w, uploadRequest(t, "/api/v1/projects/p1/versions", "valid.jar", archiveFixture(t)))
	if w.Code != 409 || blobs.put != 1 || blobs.delete != 1 || len(repo.versions) != 0 {
		t.Fatal("publish compensation", w.Code, blobs, w.Body.String())
	}
}

type scopedAuth struct {
	fakeAuth
	seen []Credentials
}

func (a *scopedAuth) Authorize(ctx context.Context, p Principal, action, project, ip string) error {
	a.seen = append(a.seen, Credentials{Action: action, ProjectID: project, IP: ip})
	if project != "allowed" || action != "download" {
		return ErrForbidden
	}
	return nil
}

func TestDownloadAuthorizesBeforeOpeningBlob(t *testing.T) {
	repo := newMemoryRepo()
	repo.versions["v1"] = domain.Version{ID: "v1", ProjectID: "private", Size: 4, Storage: domain.StoredObject{Repo: "private/repo", Tag: "secret"}}
	blobs := &trackingBlobs{}
	auth := &scopedAuth{}
	s := New(&config.Config{PublicURL: "https://bucket.example"}, auth, WithRepository(repo), WithStorage(blobs))
	w := authenticatedRequest(s, "GET", "/api/v1/versions/v1/download", "")
	if w.Code != 403 || blobs.open != 0 {
		t.Fatal("blob opened before authorization", w.Code, blobs.open)
	}
	if len(auth.seen) != 1 || auth.seen[0].Action != "download" || auth.seen[0].ProjectID != "private" {
		t.Fatal(auth.seen)
	}
	if strings.Contains(w.Body.String(), "private/repo") {
		t.Fatal("private repository leaked")
	}
}
func TestProjectPatchValidation(t *testing.T) {
	repo := newMemoryRepo()
	repo.projects["p1"] = domain.Project{ID: "p1", Slug: "test", Name: "Original", Type: "mod"}
	s := New(&config.Config{PublicURL: "https://bucket.example"}, &fakeAuth{}, WithRepository(repo))
	w := authenticatedRequest(s, "PATCH", "/api/v1/projects/p1", `{"summary":"changed"}`)
	if w.Code != 200 || repo.projects["p1"].Name != "Original" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = authenticatedRequest(s, "PATCH", "/api/v1/projects/p1", `{"slug":"../escape"}`)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	w = authenticatedRequest(s, "POST", "/api/v1/projects", `{"name":"Test","id":"injected"}`)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}
